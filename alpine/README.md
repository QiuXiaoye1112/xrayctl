# Alpine Linux

私有仓库请先按[安装说明](../README.md#安装)下载两个文件。以下在线命令仅适用于可匿名访问的仓库。

仅支持 AMD64。以 root 身份安装 `flubox` Go 静态二进制（无需 `bash` 或 `jq`）和 Xray 核心：

```sh
wget -qO- https://raw.githubusercontent.com/nulleaf/flubox/main/alpine/install.sh | sh
```

安装完成后运行 `flubox`。安装器自动识别架构、校验 SHA-256、准备最小运行依赖并配置 OpenRC 服务。再次执行上方命令即可更新。
