# T3 Code 局域网 Web Push

此目录是独立的 Node 服务。一个实例连接一个 T3 环境，只监听回环地址。Nginx 继续提供现有 HTTPS、访问控制和静态文件，新加的同源路径只代理订阅管理。Mac 要能访问浏览器的公网推送服务，iPad 要能连接 Apple 推送网络。无需 Apple 开发者账号、证书或公网入站端口。

主屏幕应用需要 iPadOS 16.4 或更高版本、受信任的 HTTPS、原来的浏览器配对和允许通知。锁屏推送只覆盖此服务器的会话完成、失败、输入和审批。PR 指南、其他环境和仅声音模式仍由运行中的网页处理。推送服务接受请求不能证明系统展示了横幅。

## 部署到 Mac

1. 在独立目录检出测试提交，保留正式前端、桌面应用及更新器。使用该提交的云端共享前端测试包，检查提交号和校验和，解压到独立静态目录。沿用之前针对 iPad 的临时路由，保证 HTML、资源、SPA 深链、主屏幕清单与 `/notification-sw.js` 都来自这一目录。保留现有站点的源和配对数据。不要把服务代码、Git 目录或私密状态放到静态目录。
2. 使用支持内置 WebSocket 的 Node 22.15+，建议 24 或 26。进入本目录执行 `npm ci --ignore-scripts --omit=dev --no-audit --no-fund`。它只装此目录锁定的独立服务依赖。不要在 Mac 上重建前端或运行源码仓库的 dev server。
3. 从当前实际运行的后端确认 T3 home、环境和对应版本的官方 CLI。选择一个空闲的本地端口，并将以下环境变量设为实际值。不要开启 shell 跟踪或输出令牌。

| 变量              | 用途                                                                                                                                                |
| ----------------- | --------------------------------------------------------------------------------------------------------------------------------------------------- |
| `T3_HOME`         | 此处 shell 变量指实际 T3 数据根目录，即包含 userdata 的目录。传给 CLI 的 `--base-dir`                                                               |
| `T3_RUNTIME_FILE` | 指向该后端 `userdata/server-runtime.json` 的绝对路径，优先使用。重连时自动跟随回环端口变化。若使用固定回环地址，取消此变量，改设 `T3_SERVER_ORIGIN` |
| `T3_PUSH_ORIGIN`  | iPad 正在使用的完整 HTTPS origin，带实际非默认端口，末尾无斜杠，不带路径。不要改域名                                                                |
| `T3_PUSH_PORT`    | 本服务的空闲本地端口，与 Nginx 的反代端口一致                                                                                                       |
| `T3_PUSH_CONTACT` | VAPID 联系方式。可使用现有非 localhost 的 HTTPS 站点 URL，或用户同意的 mailto 地址。此值会发送给推送服务                                            |
| `PUSH_STATE`      | 新的绝对路径，归登录用户独占。建议放在用户 Library/Application Support 下，避开网站目录、Git 和云盘                                                 |

首次初始化在本目录执行。将上述 `T3_RUNTIME_FILE`、`T3_PUSH_ORIGIN`、`T3_PUSH_PORT`、`T3_PUSH_CONTACT` 导出。若命令名不是 t3，用该实例自带的 CLI 路径替换。不要下载另一版 CLI 操作现场数据库。

```bash
set -euo pipefail
umask 077
t3 auth session issue --base-dir "$T3_HOME" --scope orchestration:read --scope access:read \
  --label "T3 Web Push reader" --ttl 90d --token-only | node main.mjs init "$PUSH_STATE"
node main.mjs serve "$PUSH_STATE"
```

只签发一个独立读会话，无需读取或复制 iPad 的 Cookie。初始化用官方接口校验两个只读权限并绑定环境 ID。私密目录权限为 0700，配置文件为 0600，包含读取令牌、VAPID 密钥和订阅加密密钥。配置已存在时初始化会拒绝覆盖。订阅文件加密保存，能读取整个目录的人仍能解密。切勿上传该目录或打印内容。

用另一个终端执行 `curl -fsS "http://127.0.0.1:$T3_PUSH_PORT/health"`。返回 `{"ready":true}` 表示会话、设置、配对三个事件流已就绪。正常后用 Ctrl+C 停止这个前台实例，再决定是否启用以下单个用户级 LaunchAgent。

```bash
label=local.t3code.web-push
plist="$HOME/Library/LaunchAgents/$label.plist"
mkdir -p "$HOME/Library/LaunchAgents"
test ! -e "$plist"
node launch-agent.mjs "$PUSH_STATE" > "$plist"
plutil -lint "$plist"
launchctl bootstrap "gui/$(id -u)" "$plist"
```

LaunchAgent 引用当前 Node 与服务的绝对路径。保持安装目录稳定。登录后运行，用户登出、Mac 睡眠或桌面退出连带停止内置后端时都无法发送新的会话事件。服务断线重连后取当前快照，不补发断线期间的历史完成事件。90 天到期前通过官方 CLI 换发同权限令牌，停服务后安全替换私密配置中的 token，保留原 VAPID 和存储密钥，重新启动并撤销旧读会话。丢失 VAPID 私钥需要设备重新订阅。

## 接入现有 Nginx

先备份现有配置。在当前 HTTPS 虚拟主机内添加以下路径，将占位符替换为实际端口。如果原访问限制写在其他 location 里，为这里复用完全相同的限制。保留原始 Origin 和 Cookie，禁止在日志中记录请求体、Cookie 和认证头。不要放宽 CORS，不要向外暴露服务监听端口或 health。

```nginx
location ^~ /_t3-push/ {
    # 复用站点现有访问控制
    client_max_body_size 64k;
    proxy_set_header Authorization "";
    proxy_set_header Cookie $http_cookie;
    proxy_set_header Origin $http_origin;
    proxy_pass http://127.0.0.1:<T3_PUSH_PORT>;
}
```

`proxy_pass` 末尾不要加斜杠。检查 Worker 返回 JavaScript，不要让它命中长缓存、登录重定向或 SPA 回退。先检查配置再平滑重载。当前前端和 API 只支持已配对的同源 Cookie 浏览器会话。独立服务每次请求向 T3 校验身份，监听会话撤销，拒绝跨源和任意投递地址。

## 验收与回滚

- 重新从原主屏幕图标打开。进入设置 → 通用，选择“仅通知”或“通知与声音”。先点“测试通知”确认本地展示。再点“开启 Web Push”和“测试 Web Push”，确认通知中心实际收到。两次远端测试至少间隔 10 秒。
- 前台聚焦时让另一个设备触发任务，检查应用内提示和声音没有重复。再切后台、锁屏待网页挂起、完全关闭后，分别触发新任务及审批。检查出现时间、声音、内容隐私和点击回到正确环境。网络不可达时点击详情需要恢复原站点连接。
- 设备按浏览器配对会话保存一份订阅。沿用最近同步的项目过滤、通知模式和“仅在需要时”，服务器隐藏标签实时生效。聚焦页面对具体事件确认，发送端等待约两秒，之后由发送端负责后台提醒。多标签以最近同步的范围为准。网络故障或焦点切换时仍可能漏报或重复。推送仅传通用类型、定位标识和展示选项，默认有效期 5 分钟。
- 回滚时先在 iPad 关闭 Web Push，确认按钮恢复。再执行 `launchctl bootout "gui/$(id -u)/local.t3code.web-push"` 并将本次创建的 plist 移出 LaunchAgents。通过官方会话管理仅撤销新建的读会话，恢复 Nginx 和原静态目录，检查后重载。重新打开原图标，不删除配对数据。若设备暂不可达，先停服务并撤销读会话，再安排设备取消订阅。已入队的消息可能在有效期内抵达。

## 云端维护

在本目录运行 `npm ci --ignore-scripts` 和 `npm test`。单元测试使用本地模拟接收端，不向真实设备发送消息。服务使用开源 `web-push` 的 VAPID 和加密发送实现，协议按本仓库的 T3 orchestration v2 验证。升级 Server 后先在隔离环境校验协议和订阅事件。
