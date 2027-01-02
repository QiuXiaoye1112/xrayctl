# FluBox

Linux 多协议代理服务管理工具 · AMD64 · systemd / OpenRC

[FluBox v2.0.0](https://github.com/nulleaf/flubox/releases/latest) · [配套 Xray 核心](https://github.com/nulleaf/flubox/releases/tag/xray-scoped-v26.6.27-r3) · [命令手册](CLI.md)

## 安装与更新

### Linux · systemd

```bash
curl -fsSL https://raw.githubusercontent.com/nulleaf/flubox/main/install.sh | sudo bash
```

### Alpine Linux · OpenRC · root

```sh
wget -qO- https://raw.githubusercontent.com/nulleaf/flubox/main/alpine/install.sh | sh
```

## 常用命令

| 操作 | 命令 |
| --- | --- |
| 打开管理菜单 | `flubox` |
| 查看版本 | `flubox version` |
| 查看运行状态 | `flubox status` |
| 查看日志 | `flubox logs` |
| 校验配置 | `flubox config check` |
| 列出入站 | `flubox inbound list` |
| 列出用户 | `flubox client list <入站标签>` |
| 列出证书 | `flubox cert list` |
| 刷新流量 | `flubox traffic refresh` |
| 完整命令手册 | `flubox help all` |

## 功能

- **入站协议**　VLESS、AnyTLS、NaiveProxy、SS2022、Hysteria2、Tsubasa v2、SOCKS5、HTTP
- **出站与分流**　SOCKS5、HTTP、本机 IPv4 / IPv6、双栈回退、入站与用户级域名规则
- **证书**　Let's Encrypt 自动签发与续期、PEM 导入
- **流量**　按用户独立计量、月度配额、自定义重置时间
- **运维**　配置预检、重启失败回滚、备份恢复、BBR 管理

[流量与协议设置](CLI.md#流量与协议设置) · [环境变量](internal/config/paths.go)

## 默认路径

| 内容 | 路径 |
| --- | --- |
| 管理命令 | `/usr/local/sbin/flubox` |
| 改版核心 | `/usr/local/lib/flubox/xray` |
| 配置文件 | `/etc/flubox/config.json` |
| 元数据 | `/etc/flubox/flubox.meta.json` |
| 证书 | `/etc/flubox/certs/` |
| 流量记录 | `/var/lib/flubox/traffic.json` |
| 备份 | `/var/backups/flubox/` |
| 日志 | `/var/log/flubox/` |

## 许可

[GNU GPL v3 或更高版本](COPYING) · [源码与依赖许可](https://github.com/nulleaf/flubox/releases/download/v2.0.0/flubox-2.0.0.zip)

[Mihomo 的 Tsubasa 协议库](https://github.com/MetaCubeX/mihomo/tree/5b5893115515/transport/tsubasa)、[sing-anytls](https://github.com/SagerNet/sing-anytls/tree/3d7db6ab4eb1)、[sing](https://github.com/SagerNet/sing/tree/v0.8.14) 和 [sing-vmess](https://github.com/SagerNet/sing-vmess/tree/v0.2.8)
