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
Ring<8192> tx;  // A complete v1 frame (16 + 4096 bytes) fits before publication.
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
        return;
    }

    usb_serial_jtag_ll_clr_intsts_mask(rx_irq);
    const std::uint32_t count = USB_SERIAL_JTAG.out_ep1_st.out_ep1_rec_data_cnt;
    const auto received = std::min(count, packet_size);
    for (std::uint32_t i = 0; i < received; ++i) {
        rx.bytes[(head + i) & rx.mask] = USB_SERIAL_JTAG.ep1.val;
    }
    rx.head.store(head + received, std::memory_order_release);
    if (head == tail && received != 0) {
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
    for (std::uint32_t i = 0; i < count; ++i) {
        USB_SERIAL_JTAG.ep1.val = tx.bytes[(tail + i) & tx.mask];
    }
    usb_serial_jtag_ll_txfifo_flush();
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
    const auto result = esp_intr_alloc(ETS_USB_SERIAL_JTAG_INTR_SOURCE, ESP_INTR_FLAG_LEVEL1,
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
        if (!deadline.take(rx_event)) {
            return 0;
        }
        head = rx.head.load(std::memory_order_acquire);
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

bool write_frame(std::span<const std::uint8_t> frame, TickType_t timeout)
{
    if (!interrupt_handle || frame.empty() || frame.size() > tx.capacity) {
        return false;
    }
    Deadline deadline(timeout);
    if (!deadline.take(writer)) {
        return false;
    }
    const auto head = tx.head.load(std::memory_order_relaxed);
    const auto size = static_cast<std::uint32_t>(frame.size());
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
    const auto slot = head & tx.mask;
    const auto first = std::min(size, tx.capacity - slot);
    std::memcpy(tx.bytes + slot, frame.data(), first);
    std::memcpy(tx.bytes, frame.data() + first, size - first);
    tx.head.store(head + size, std::memory_order_release);
    enable_irq(tx_irq);
    xSemaphoreGive(writer);
    return true;
}

}  // namespace bridge::usb
