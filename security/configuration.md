# 安全配置与兼容性

## 管理员登录与密码变更

`/api/auth/login` 对每个实际 TCP 来源每分钟允许 10 次尝试，全实例的单一管理员账号每分钟允许 100 次尝试。达到限制时返回 HTTP 429 与 `Retry-After`。限流独立于伪装门控，不信任客户端可填写的 `X-Forwarded-For` / `X-Real-IP`。反向代理后的客户端会共用代理来源的额度。窗口和来源记录保存在进程内，重启会重置。

密码变更会在同一数据库事务中替换密码、增加凭据版本并移除旧 refresh token。版本写入失败会回滚密码；并发使用同一旧密码的变更只允许一个成功。登录只会签发密码验证前捕捉的版本，避免在密码重置期间把旧密码换成新版本凭据。

初始设置仍由现有门控保护：非 loopback 监听默认开启门控，loopback 默认关闭；`ARTEX_GATE=on` / `off` 可以显式指定。使用 loopback 后端加公开反向代理时，应显式开启门控或在代理层限制初次设置访问。

## LLM 与 MCP 的凭据

测试、列模型、更新全局 LLM 和保存 profile 时，空 API key 只有在提供商、规范化后的 endpoint 和代理均未改变时才复用已存凭据。更改其中任一项需要重新填写凭据；模型、限流和思考参数等普通编辑仍可保留原凭据。官方默认 URL、常见完整 API 路径、主机名大小写和默认端口会被规范化。

本机和企业内网的 LLM endpoint 仍受支持；企业内网 MCP endpoint 可直接配置，本机 MCP 则需按下述规则显式启用。HTTP 客户端允许同来源的路径重定向，但拒绝跨 scheme、主机或端口转发 API key。ScopeSentry 更改 URL 时也要求重新提供 API key；现有私网连接用途保持可用。

MCP HTTP 的单个 JSON response、SSE 行和完整 event 均限制为 8 MiB。Legacy SSE 握手最长 120 秒并服从调用方更短的 deadline；握手完成后，调用方初始化 context 取消不会终止已建立的长期 stream。

### MCP HTTP 目标地址

配置的 MCP HTTP / SSE 连接默认在实际 TCP 拨号时拒绝 loopback、link-local 和云元数据地址，包括 DNS 解析及同来源重定向后的地址。需要连接受信任的本机 MCP 服务时，在 ARTEX 进程或容器环境中显式设置 `ARTEX_MCP_ALLOW_LOCAL=1`；这会放行配置的本机目标，故应仅用于已授权的部署。ARTEX 自行启动的 Penelope MCP 使用限定为 `127.0.0.1` 的内部连接，不需要此设置。

MCP HTTP / SSE 不使用进程的 `HTTP_PROXY` 或 `HTTPS_PROXY`，以确保拨号检查见到 MCP 目标的真实地址；配置的 MCP endpoint 必须可由 ARTEX 直接连接。此规则不影响 LLM 代理设置或下述 stdio MCP 子进程的环境变量。

stdio MCP 子进程只自动保留 PATH、HOME、临时目录、locale 和证书路径等运行所需的环境值。服务器的数据库、LLM 等其它环境值会在启动子进程前清空。MCP 明确配置的环境变量优先并会保留；依赖代理、特定 API key 或其它环境变量的 MCP 应在自己的环境配置中填写。此功能减少无意继承的凭据，不是进程沙箱。

## 自定义命令模板

`command` 工具的 placeholder 只在原始模板中替换一次；参数值中的 `{other}` 不会再次展开。普通命令参数支持 `printf %s {args}`、`printf %s "{args}"` 和 `printf %s '{args}'`，也支持同一个参数的字面前后缀与普通管道。参数中的 `$()`、反引号、引号和换行会按所在的引号环境编码，保留为参数数据。

参数名须以英文字母或下划线开头，之后可用英文字母、数字、下划线、点和连字符。保存和执行参数化命令时都会验证 Bash 语法。算术表达式、变量展开、heredoc、反引号命令替换、区块、循环、子 shell 或函数等不支持位置中的 placeholder 会明确报错；旧记录和编辑器试跑也执行同一检查。请将值移动到普通命令参数，复杂逻辑则使用 Python `script` 工具并从 JSON stdin 读取参数。

参数化模板不接受反斜线紧接换行的续行写法，请把对应命令写在同一行；正常换行分隔不同命令仍受支持。这个限制避免 shell 消除续行后改变占位符的解释环境。

Windows 的底层执行器使用 PowerShell，暂不支持参数化 `command`，会在保存和执行时明确拒绝；没有上述 placeholder 的静态命令保持原样。

命令模板本身是受信任的代码。显式使用 `eval`、`sh -c` 或其它解释器执行参数内容的模板，仍会把对应的代码执行能力授予调用方；参数跳脱不能将这类模板变成仅接收数据的工具。

## 录制代理的目标 TLS

默认验证上游目标证书。对于明确授权的自签或无效证书测试目标，可以设置 `ARTEX_PROXY_SSL_INSECURE=true` 或 `1`；未设置、`false`、`0` 和其它值均保持验证。该例外接受未验证的目标身份，应按测试范围明确选择。

## SMTP

`tls=true` 仍表示隐式 TLS，通常用于端口 465。`tls=false` 通常用于 587，默认要求服务器提供 STARTTLS；服务器不支持或 TLS 握手失败时不发送邮件正文。

明确可信且不支持 TLS 的中继可在渠道设置中开启“允许明文邮件”（`allow_insecure=true`）。这允许在对端未提供 STARTTLS 时明文投递，包括漏洞详情；已经开始但失败的 TLS 握手不会降级。更改此选项时须重新填写该渠道保存的密码。使用本机中继还须保留现有的 `ARTEX_NOTIFY_ALLOW_LOCAL=1` 配置。

## 安装与重置脚本

`install.sh` 在 **全部 Docker** 或脚本代拉 PostgreSQL 容器时，要求先按 Docker 官方文档安装 Docker / Compose，不再下载并直接执行在线安装脚本。仅用 **本地编译** 并连接已有 PostgreSQL 时不需要 Docker。生成的 `config.json` 以 0600 权限原子替换；新建和复用的 `.env` 均设置为 0600。

`reset-password.sh` 只读取 `.env` 中的 `POSTGRES_USER`、`POSTGRES_DB`、`POSTGRES_PASSWORD` 字面值，文件上限 64 KiB。支持空值、普通值、单引号值和没有展开/转义的双引号值；值含空格或 `$` 时用单引号，例如 `POSTGRES_PASSWORD='literal$value with spaces'`。不会执行 shell 代码或进行 `${...}`、命令替换、反斜杠转义。使用 Compose 插值的部署应显式提供已展开的数据库参数。未知变量不能覆盖脚本的 SQL、PATH 或执行方式。

重置脚本不再输出 DSN 内容。应用日志对 PostgreSQL URL 中的密码和全部 query options 隐藏值，对 keyword / malformed DSN 输出固定遮罩。

## PostgreSQL 回归验证

安全回归使用单独的 `ARTEX_AUTH_TEST_DSN`，指向可丢弃的测试 PostgreSQL。每个用例创建并删除自己的 schema。未设置时会明确 SKIP；需要数据库行为保证的 CI 应将这些跳过视为未完成验证，而非通过。密码重置脚本的数据库用例还需要 `psql` 与测试角色创建 `pgcrypto` 的权限。
