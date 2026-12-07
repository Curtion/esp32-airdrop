## 说明

利用`ESP32-C5`实现的`AirDrop`功能, 让`iOS`设备能够无需安装软件, 使用系统自带的隔空投送功能把文件发送到`Windows`中, `iOS`打开`所有人(10分钟)`后也可反向传输文件到手机中, 实测速度可以达到`800KiB/s`左右。

项目分为三部分组成

1. Web 端: 负责刷写固件 https://curtion.github.io/esp32-airdrop/
2. ESP32-C5 固件: 使用`ESP-IDF v6.1.1`开发, 适配`ESP32-C5`芯片, 主要实现`AirDrop`协议, 以及文件传输功能
3. Windows 端: 使用`go`开发, 主要与`ESP32-C5`进行通信, 接收文件并保存到本地, 也可以将本地文件发送到`iOS`设备中

## 使用流程

1. `ESP32-C5`开发板连接USB口进入WEB端刷写固件
2. 下载上位机启动
3. 开始使用

## 实测硬件

> 该店铺与作者无关

【淘宝】7天无理由退货 https://e.tb.cn/h.jrUAV5m9qn8aF0L?tk=KGZ369bQaFx CZ001 「ESP32-C5核心板开发板 双频WiFi6 蓝牙5 兼容 ESP32-C5-DevKitC-1」
点击链接直接打开 或者 淘宝搜索直接打开

`ESP32-C5 N16R8开发板`

## AI说明

当前项目完全由`Gemini 4 Neon` + `GPT 6.2 Astra` 完成。

![main](./images/main.png)

![transport](./images/transport.png)