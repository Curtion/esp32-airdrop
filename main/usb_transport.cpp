#include "usb_transport.hpp"

#include <algorithm>
#include <atomic>
#include <cstring>

#include "esp_attr.h"
#include "esp_intr_alloc.h"
#include "esp_private/periph_ctrl.h"
#include "freertos/semphr.h"
#include "freertos/task.h"
#include "hal/usb_serial_jtag_ll.h"
#include "soc/interrupts.h"

namespace bridge::usb {
namespace {

constexpr std::uint32_t packet_size = 64;
constexpr auto rx_irq = USB_SERIAL_JTAG_INTR_SERIAL_OUT_RECV_PKT;
constexpr auto tx_irq = USB_SERIAL_JTAG_INTR_SERIAL_IN_EMPTY;

// Each cursor has one owner. Release publishes the bytes or frees their slots.
// Unsigned subtraction continues to give occupancy across cursor rollover.
template<std::uint32_t Size>
struct Ring {
    static_assert((Size & (Size - 1)) == 0);
    static constexpr auto capacity = Size;
    static constexpr auto mask = Size - 1;
    std::uint8_t bytes[Size]{};
    std::atomic<std::uint32_t> head{};
    std::atomic<std::uint32_t> tail{};
};

static_assert(std::atomic<std::uint32_t>::is_always_lock_free);
Ring<4096> rx;
Ring<16384> tx;  // Holds nearly four full 4112-byte v1 frames for bubble-free USB IN streaming.
StaticSemaphore_t rx_event_storage, tx_event_storage, writer_storage;
SemaphoreHandle_t rx_event, tx_event, writer;
intr_handle_t interrupt_handle;
portMUX_TYPE irq_mask_lock = portMUX_INITIALIZER_UNLOCKED;
std::atomic<std::uint32_t> tx_wait_size{};
std::atomic<bool> rx_paused{};
bool last_packet_full;  // Owned by the ISR.

void IRAM_ATTR receive_packet(BaseType_t& woken)
{
    const auto head = rx.head.load(std::memory_order_relaxed);
    const auto tail = rx.tail.load(std::memory_order_acquire);
    if (rx.capacity - (head - tail) < packet_size) {
        // Leave both the packet and its pending IRQ intact. The full FIFO NAKs
        // subsequent OUT transactions until the reader makes room.
        usb_serial_jtag_ll_disable_intr_mask(rx_irq);
        rx_paused.store(true, std::memory_order_release);
        xSemaphoreGiveFromISR(rx_event, &woken);
        return;
    }

    usb_serial_jtag_ll_clr_intsts_mask(rx_irq);
    const std::uint32_t count = USB_SERIAL_JTAG.out_ep1_st.out_ep1_rec_data_cnt;
    const auto received = std::min(count, packet_size);
    const auto slot = head & rx.mask;
    if (slot + received <= rx.capacity) {
        auto* dst = rx.bytes + slot;
        volatile auto* ep1 = &USB_SERIAL_JTAG.ep1.val;
        std::uint32_t i = 0;
        for (; i + 8 <= received; i += 8) {
            dst[i] = *ep1; dst[i + 1] = *ep1; dst[i + 2] = *ep1; dst[i + 3] = *ep1;
            dst[i + 4] = *ep1; dst[i + 5] = *ep1; dst[i + 6] = *ep1; dst[i + 7] = *ep1;
        }
        for (; i < received; ++i) {
            dst[i] = *ep1;
        }
    } else {
        volatile auto* ep1 = &USB_SERIAL_JTAG.ep1.val;
        for (std::uint32_t i = 0; i < received; ++i) {
            rx.bytes[(head + i) & rx.mask] = *ep1;
        }
    }
    const auto next_head = head + received;
    rx.head.store(next_head, std::memory_order_release);
    // Wake immediately on short packets (control frames & end-of-frame) or once
    // 1 KiB accumulates, cutting bulk-stream task wakeups by 16x while keeping 3 KiB headroom.
    if (received < packet_size || (next_head - tail >= 1024 && head - tail < 1024)) {
        xSemaphoreGiveFromISR(rx_event, &woken);
    }
}

void IRAM_ATTR transmit_packet(BaseType_t& woken)
{
    if (!usb_serial_jtag_ll_txfifo_writable()) {
        usb_serial_jtag_ll_clr_intsts_mask(tx_irq);
        return;
    }
    const auto head = tx.head.load(std::memory_order_acquire);
    const auto tail = tx.tail.load(std::memory_order_relaxed);
    const auto count = std::min(head - tail, packet_size);
    if (count == 0) {
        usb_serial_jtag_ll_disable_intr_mask(tx_irq);
        if (last_packet_full) {
            // A 64-byte final packet needs a ZLP to complete the host read.
            usb_serial_jtag_ll_clr_intsts_mask(tx_irq);
            usb_serial_jtag_ll_txfifo_flush();
            last_packet_full = false;
        }
        // Otherwise leave IN_EMPTY pending so the next writer starts the ISR.
        return;
    }

    usb_serial_jtag_ll_clr_intsts_mask(tx_irq);
    const auto slot = tail & tx.mask;
    if (slot + count <= tx.capacity) {
        const auto* src = tx.bytes + slot;
        volatile auto* ep1 = &USB_SERIAL_JTAG.ep1.val;
        std::uint32_t i = 0;
        for (; i + 8 <= count; i += 8) {
            *ep1 = src[i]; *ep1 = src[i + 1]; *ep1 = src[i + 2]; *ep1 = src[i + 3];
            *ep1 = src[i + 4]; *ep1 = src[i + 5]; *ep1 = src[i + 6]; *ep1 = src[i + 7];
        }
        for (; i < count; ++i) {
            *ep1 = src[i];
        }
    } else {
        volatile auto* ep1 = &USB_SERIAL_JTAG.ep1.val;
        for (std::uint32_t i = 0; i < count; ++i) {
            *ep1 = tx.bytes[(tail + i) & tx.mask];
        }
    }
    // Hardware auto-flushes full 64-byte packets; flush explicitly only for short packets.
    if (count < packet_size) {
        usb_serial_jtag_ll_txfifo_flush();
    }
    last_packet_full = count == packet_size;
    tx.tail.store(tail + count, std::memory_order_release);
    const auto wanted = tx_wait_size.load(std::memory_order_relaxed);
    if (wanted != 0 && tx.capacity - (head - tail - count) >= wanted) {
        tx_wait_size.store(0, std::memory_order_relaxed);
        xSemaphoreGiveFromISR(tx_event, &woken);
    }
}

void IRAM_ATTR handle_interrupt(void*)
{
    BaseType_t woken = pdFALSE;
    const auto pending = usb_serial_jtag_ll_get_intsts_mask();
    if (pending & rx_irq) {
        receive_packet(woken);
    }
    if (pending & tx_irq) {
        transmit_packet(woken);
    }
    if (woken == pdTRUE) {
        portYIELD_FROM_ISR();
    }
}

class Deadline {
public:
    explicit Deadline(TickType_t ticks) : remaining_(ticks) { vTaskSetTimeOutState(&start_); }
    bool take(SemaphoreHandle_t semaphore)
    {
        xTaskCheckForTimeOut(&start_, &remaining_);
        return xSemaphoreTake(semaphore, remaining_) == pdTRUE;
    }

private:
    TickType_t remaining_;
    TimeOut_t start_{};
};

void enable_irq(std::uint32_t mask)
{
    // Only the register read/modify/write must exclude the single C5 ISR.
    portENTER_CRITICAL(&irq_mask_lock);
    usb_serial_jtag_ll_ena_intr_mask(mask);
    portEXIT_CRITICAL(&irq_mask_lock);
}

}  // namespace

esp_err_t init()
{
    if (interrupt_handle) {
        return ESP_ERR_INVALID_STATE;
    }
    rx_event = xSemaphoreCreateBinaryStatic(&rx_event_storage);
    tx_event = xSemaphoreCreateBinaryStatic(&tx_event_storage);
    writer = xSemaphoreCreateMutexStatic(&writer_storage);
    PERIPH_RCC_ATOMIC() {
        usb_serial_jtag_ll_enable_bus_clock(true);
    }
    usb_serial_jtag_ll_phy_set_defaults();
    usb_serial_jtag_ll_disable_intr_mask(USB_SERIAL_JTAG_LL_INTR_MASK);
    // Boot firmware may already have acknowledged IN_EMPTY. Prime a completion
    // in that case, so READY can be queued even before the host opens the port.
    if (!(usb_serial_jtag_ll_get_intraw_mask() & tx_irq) && usb_serial_jtag_ll_txfifo_writable()) {
        usb_serial_jtag_ll_txfifo_flush();
    }
    // FreeRTOS semaphore calls can be in flash. Mask this ISR during flash ops.
    // Level 3 preempts Wi-Fi/DMA Level 1 interrupts so the 64-byte EP1 FIFO stays fed.
    const auto result = esp_intr_alloc(ETS_USB_SERIAL_JTAG_INTR_SOURCE, ESP_INTR_FLAG_LEVEL3,
                                       handle_interrupt, nullptr, &interrupt_handle);
    if (result == ESP_OK) {
        enable_irq(rx_irq);
    }
    return result;
}

std::size_t read(std::span<std::uint8_t> destination, TickType_t timeout)
{
    if (!interrupt_handle || destination.empty()) {
        return 0;
    }
    Deadline deadline(timeout);
    const auto tail = rx.tail.load(std::memory_order_relaxed);
    auto head = rx.head.load(std::memory_order_acquire);
    while (tail == head) {
        const bool taken = deadline.take(rx_event);
        head = rx.head.load(std::memory_order_acquire);
        if (!taken) {
            if (tail == head) {
                return 0;
            }
            break;
        }
    }
    const auto count = std::min<std::size_t>(head - tail, destination.size());
    const auto slot = tail & rx.mask;
    const auto first = std::min<std::size_t>(count, rx.capacity - slot);
    std::memcpy(destination.data(), rx.bytes + slot, first);
    std::memcpy(destination.data() + first, rx.bytes, count - first);
    rx.tail.store(tail + count, std::memory_order_release);
    if (rx_paused.load(std::memory_order_acquire) && rx.capacity - (head - tail - count) >= packet_size) {
        rx_paused.store(false, std::memory_order_relaxed);
        enable_irq(rx_irq);
    }
    return count;
}

bool write_frame_parts(std::span<const std::uint8_t> head_part, std::span<const std::uint8_t> body_part,
                       TickType_t timeout)
{
    const std::size_t total = head_part.size() + body_part.size();
    if (!interrupt_handle || total == 0 || total > tx.capacity) {
        return false;
    }
    Deadline deadline(timeout);
    if (!deadline.take(writer)) {
        return false;
    }
    const auto head = tx.head.load(std::memory_order_relaxed);
    const auto size = static_cast<std::uint32_t>(total);
    // Publish the wake threshold before testing free space, so an interrupt
    // between the test and blocking cannot lose the wakeup.
    tx_wait_size.store(size, std::memory_order_relaxed);
    while (tx.capacity - (head - tx.tail.load(std::memory_order_acquire)) < size) {
        if (!deadline.take(tx_event)) {
            tx_wait_size.store(0, std::memory_order_relaxed);
            xSemaphoreGive(writer);
            return false;
        }
    }
    tx_wait_size.store(0, std::memory_order_relaxed);
    auto copy_into = [](std::uint32_t pos, std::span<const std::uint8_t> src) {
        if (src.empty()) return pos;
        const auto slot = pos & tx.mask;
        const auto len = static_cast<std::uint32_t>(src.size());
        const auto first = std::min(len, tx.capacity - slot);
        std::memcpy(tx.bytes + slot, src.data(), first);
        if (len > first) {
            std::memcpy(tx.bytes, src.data() + first, len - first);
        }
        return pos + len;
    };
    const auto next = copy_into(copy_into(head, head_part), body_part);
    tx.head.store(next, std::memory_order_release);
    enable_irq(tx_irq);
    xSemaphoreGive(writer);
    return true;
}

bool write_frame(std::span<const std::uint8_t> frame, TickType_t timeout)
{
    return write_frame_parts(frame, {}, timeout);
}

}  // namespace bridge::usb
