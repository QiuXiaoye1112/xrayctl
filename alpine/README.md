# Alpine Linux

以 root 身份安装统一发行版和 Xray 核心：

```sh
wget -qO- https://raw.githubusercontent.com/QiuXiaoye1112/xrayctl/main/alpine/install.sh | sh
```

安装完成后运行 `xrayctl`。安装器准备所需依赖并配置 OpenRC 服务；x86_64 默认使用 26.12.22 配套核心，允许不同入站的 HTTP 和 SOCKS5 账号同名。再次执行上方命令即可更新。首次切换核心会短暂重启正在运行的 Xray。
