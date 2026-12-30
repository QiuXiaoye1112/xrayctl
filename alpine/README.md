# Alpine Linux

仅支持 AMD64。以 root 身份安装 `xrayctl` Go 静态二进制（无需 `bash` 或 `jq`）和 Xray 核心：

```sh
wget -qO- https://raw.githubusercontent.com/QiuXiaoye1112/xrayctl/main/alpine/install.sh | sh
```

安装完成后运行 `xrayctl`。安装器自动识别架构、校验 SHA-256、准备最小运行依赖并配置 OpenRC 服务；支持从旧版 Bash `xrayctl` 无缝升级。再次执行上方命令即可更新。
