# Mac 局域网 HTTPS 和 Web Push

仅限当前登录用户。**仅用桌面版无需执行本页命令**。普通更新不会配置网络、安装软件、修改证书信任或签发会话。以下命令不使用 sudo。现有正式版需等到包含四个文件的新发布完成才能在线成组升级。离线试装先看下一节。

## 云端试装包

仅在同意测试的隔离 Mac 或测试用户下操作。解压后在包目录执行。macOS 可能限制未签名工具，遵循本机政策。不要关闭安全防护。先检查校验值和来源。所有人都只能从可信渠道获得安装包，文件内的摘要不能替代签名。

```sh
shasum -a 256 -c SHA256SUMS
case "$(uname -m)" in
  arm64) trial="$PWD/t3-frontend-darwin-arm64" ;;
  x86_64) trial="$PWD/t3-frontend-darwin-amd64" ;;
esac
export T3_TRIAL_DIR="$PWD"
up="$HOME/.t3/frontend-updater/t3-frontend"
```

试装版用编译时固定的清单摘要读取同目录文件，不联网拉取更新器或发布包。登录和定时任务不继承终端变量。若要测试定时检查，先按下方对应流程安装更新器，等它创建私密目录后再复制这四个文件。不能放到网站中。

```sh
test -x "$up" && mkdir -p "$HOME/.t3/frontend-updater/trial"
cp t3code-web.zip t3code-web-push.zip t3code-deployment.json update-frontend.sh "$HOME/.t3/frontend-updater/trial/"
```

正式版发布后用新渠道的 `install.sh --binary-only` 换回正式更新器，运行 `"$up" check`。已接管时不能换回只懂单个 ZIP 的旧工具。

## 已有 Mac 接管

### 只读兼容性复核

只运行当前开发提交编译的临时程序。不需要安装、替换更新器或下载正式发布包。请保持原站点、桌面 Server 和推送任务运行。在仓库根目录、已具备 Go 工具链的测试环境中执行以下命令。

```sh
git rev-parse HEAD
tmp="$(mktemp -d)"
(cd frontend-updater && go build -trimpath -o "$tmp/t3-frontend" .) &&
  "$tmp/t3-frontend" lan adopt
```

连续运行两次预览，记录各自退出码。核对三个用户任务，确认 Nginx 和推送 PID、配置文件及私密状态文件的修改时间与订阅数量未变。预览不会执行 nginx -t 或重载。只需反馈脱敏结果。现场复核到此结束，不执行下面的安装命令。

对于原有双监听站点，检查同一 TLS 端口的回环和本机明确 IPv4 地址，核对实际进程的全部监听。使用原 HTTPS 主机名逐个比较站点证书、首页和 Worker。推送上游取自原 serve 目录中的配置，桌面上游按其中指定的运行记录或固定回环地址复核。仅 HTTPS 常驻任务可以在 KeepAlive 为 true 时省略 RunAtLoad。保留原 plist、相对配置名和 -e stderr 日志策略。原有网段和合并代理路由原样保留，不套用新机模板。无法验证的加载参数、绑定或代理规则会阻止接管。

### 确认启用后

只读预览通过与线上发布完整性分别验证。正式联动升级要求 deployment-protocol 返回 1，并且同组四份发布文件和摘要完整。旧发布缺件时不会拆开更新。

先在旧更新器仍在运行时用试装包中的 `"$trial" lan adopt` 只读预览。确认三个用户任务、同一前端目录、证书和服务健康。确认后执行 `"$trial" install --binary-only`，仅换更新器。正式渠道升级的旧工具会先完成本轮，**下一次运行**才使用新工具。可运行 `"$up" deployment-protocol` 核对返回 1。

```sh
up="$HOME/.t3/frontend-updater/t3-frontend"
"$up" lan adopt
"$up" lan adopt --apply
"$up" update
"$up" status
# 需要撤回已完成的成组更新时执行
# "$up" rollback
```

接管仅保存本机记录，不换证书、不改现有 Nginx 和登录任务、不重启服务。推送私密目录以原 LaunchAgent 的 serve 参数为准，旧测试目录名不能用来判断是否已废弃。保持原主屏幕图标、完整 HTTPS 源、Cookie、配对、偏好、只读令牌、VAPID 和存储密钥。不要执行 init、重新签发、清数据或为验证先退订。旧站点必须是独立用户前缀，原网络规则作为本地覆盖项保留。未知 include、多站点、非标准参数、外部改动和无法验证的实际进程会阻止接管或更新。先对照本机原始文件修复差异再预览，不能为通过检查删掉访问控制。不要发送原始配置或日志给他人。

## 新 Mac 安装

先打开匹配的官方稳定桌面版。正式渠道用原安装器。试装时在上面的终端执行 `"$trial" install --no-schedule` 先安装共享前端，桌面菜单 **View → Use Custom Frontend…** 指向 `~/.t3/custom-frontend`。使用现有支持 auth_request 的 Nginx。推送另需 Node 22.15+、与当前后端匹配且可执行的 t3 CLI 和可用的对外网络。软件需用户自行选择和安装。

复制 `lan.example.json` 到私密本地目录，替换示例中的每个值。origin 使用 iPad 可解析的唯一 HTTPS 主机及端口，listen 为 Mac 固定的私有 IPv4。allow 只列可以直接访问并首次配对的地址，尽量使用单个地址。paired 网段中的其他地址还要通过内部 Cookie 检查。仅 HTTPS 时删除 paired、pushPort、node、cli、contact。内置后端实际端口取自运行记录。自定义数据目录可用 home 指定包含 userdata 的真实绝对目录。contact 会交给推送供应商。可以同时指定现有 cert 和 key 的绝对路径使用外部证书。

```sh
up="$HOME/.t3/frontend-updater/t3-frontend"
cfg="$HOME/.t3/lan.json"
"$up" lan install "$cfg"
"$up" lan install "$cfg" --apply
"$up" status
# 后续有上一组时可以撤回更新
# "$up" rollback
# 首次安装没有上一组时可停用或卸载
# "$up" lan stop --apply
```

只有明确执行带 --apply 的安装才会建立用户级站点。首次初始化只申请 orchestration:read 和 access:read，令牌通过管道交给服务。若签发令牌后意外中断且 config.json 尚未落盘，先通过官方会话管理核对并撤销这次未完成安装产生的孤立读会话，再处理 reader-issued 标记。不要对已有身份执行该操作。中断后保留原参数重试。端口被占用时先排查，不能停掉未知进程。

没有外部证书时，首次安装在 `~/.t3/web-https/` 生成独立 CA 和站点私钥。只把公开的 `ca.crt` 安全传给 iPad，核对指纹后在设置中安装描述文件，按需在「通用 → 关于本机 → 证书信任设置」明确启用完全信任。系统会信任该 CA 签发的证书，妥善保护 ca.key。用允许直接访问的地址打开原定 HTTPS 源，通过 T3 官方配对入口配对并添加到主屏幕。首次从图标启动确认配对，在通知设置中主动启用 Web Push。仅 HTTPS 不提供基于推送服务的动态配对检查。

## 维护

- `"$up" check` 复用登录和每小时任务，`"$up" update` 手动检查。新版 update-frontend.sh 在受管目录存在时转交同一把锁。将所有旧脚本副本替换为同一发布的版本，停用旧的 rsync 任务。旧副本无法自动感知接管。保留 --dry-run 预览。
- `"$up" status` 查看前端、服务安装与实际进程、HTTPS 校验、事件流、订阅数量、证书与读会话到期时间。错误只按类别呈现。回环 health 就绪代表三个事件流已连接。桌面后启动时等待原服务重连，下轮继续，不补历史提醒。
- `"$up" lan template` 预览新机模板差异，确认后追加 --apply。按本机参数渲染，在用户前缀下先验证候选配置，再平滑重载。保留已有站点的自定义规则，不自动套用新模板。配置被手动更改时先恢复登记版本，再单独评审变更。没有配置变化时无需重载。
- 到期前 30 天提示 HTTPS 续期。新机用 `"$up" lan renew` 预览，追加 --apply 仅替换叶证书和站点私钥。已有站点或外部证书沿用原 CA 和签发工具，使用原主机名与 SAN，备份并在原路径换叶证书和密钥，执行 `"$up" lan reload --apply` 验证并重载。失败恢复原文件。原 CA 过期须单独规划信任迁移。只读会话到期前 14 天提示，按服务说明单独维护，例行更新不换令牌。
- `"$up" uninstall` 仅停止登录和定时更新。用 `"$up" install` 可重新登记。`"$up" lan stop --apply` 停用两个局域网任务并暂停成组切换，`"$up" lan start --apply` 恢复。`"$up" lan uninstall --apply` 停止并移出受管 LAN 任务，退出接管，保留证书、配置、部署记录和私密数据，桌面更新独立保留。上述 LAN 操作去掉 --apply 可预览。
- 回滚和断电恢复只切代码与必要配置。保留 PUSH_STATE 下的最新数据，绝不把旧 subscriptions.bin 复制回去。备份在私密目录旁的 .t3-private-backups，限用户读取，定期人工检查保留策略。手动回滚按完整清单暂停自动重装，新的清单或主动 update 可重试。历史发布缺少服务包、资产上传中、桌面版本变化或摘要不符时保留原版。

## 真机验收

登录重启一次，先不启动桌面，核对单实例和等待状态，再启动桌面确认事件流恢复。检查原站点地址、配对、偏好、订阅数量、Worker、其他会话和草稿。验证 iPad 在限定网络换 IP 后仍可用，未配对设备和跨源请求仍受限。间隔至少 10 秒点两次「测试 Web Push」，记录不同的脱敏消息编号、Worker 回执、通知中心与声音。HTTP 201 只表示网关接受。再分前台、后台、锁屏待挂起和划掉应用，用真实会话完成和审批或输入事件核对去重、点击回到目标会话、重开后订阅状态。不要用本地「测试通知」代替远程投递。
