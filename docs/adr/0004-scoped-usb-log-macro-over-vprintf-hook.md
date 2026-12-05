# 使用单入口业务日志宏替代 `esp_log_set_vprintf` 钩子

**桥接器**固件不通过 `esp_log_set_vprintf` 截获全局 `ESP_LOG` 转发到 USB，而是在业务模块中统一使用薄封装日志宏（`AD_LOGE/W/I/D(mod, fmt, ...)`）：单次调用同时向 UART0 输出标准 `ESP_LOG`，并仅当日志级别不超过当前 USB 日志阈值时，以结构化字段（`level`、`module` 枚举、`uptime_ms`、纯 UTF-8 文本）非阻塞投入 USB `LOG` 发送队列。

## Considered Options

- **通过 `esp_log_set_vprintf` 统一拦截所有 `ESP_LOG`**：无需自定义日志宏，但会把 ESP-IDF 底层 Wi-Fi、lwIP、mbedTLS、BT 驱动的大量调试与警告噪音一并带入 USB 协议通道，且需要从已格式化的字符串中反解析日志级别、模块标签与 ANSI 颜色转义序列。
- **在业务代码中分别维护 UART0 `ESP_LOG` 与 USB `LOG` 两套调用**：调用点重复且容易遗漏或级别不一致。

## Consequences

- ESP-IDF 底层驱动日志与崩溃栈天然隔离在 UART0，USB 日志通道无杂音、无 ANSI 转义且无需字符串反解析。
- 业务模块编写日志时应统一调用 `AD_LOG*` 而非裸调 `ESP_LOG*`，以确保**上位机**按需调高日志级别时能看到完整业务上下文。
