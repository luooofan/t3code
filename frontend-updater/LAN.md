# Mac 局域网 HTTPS 和 Web Push

仅限当前登录用户。**仅用桌面版无需执行本页命令**。普通更新不会配置网络、安装软件、修改证书信任或签发会话。以下命令不使用 sudo。已在使用局域网站点的用户可直接跳到[已有 Mac 接管](#已有-mac-接管)。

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

试装结束后用正式渠道的 `install.sh --binary-only` 换回正式更新器，运行 `"$up" check`。已接管时不能换回只懂单个 ZIP 的旧工具。

## 已有 Mac 接管

### 从 GitHub 下载正式更新器并预览

保持桌面 Server、推送任务和原站点运行。使用 [frontend-updater 发布页](https://github.com/luooofan/t3code/releases/tag/frontend-updater) 的独立更新器。该渠道标记为预发布，以便把 Latest 留给前端。无需编译或安装试装版。

以下命令将更新器下载到临时目录，核对 SHA-256 和接管协议，再执行只读预览。请在同一终端完成后续步骤。任一步失败就停下，保留原配置。

```sh
tmp="$(mktemp -d)" && (
  set -eu
  cd "$tmp"
  base=https://github.com/luooofan/t3code/releases/download/frontend-updater
  case "$(uname -m)" in
    arm64) name=t3-frontend-darwin-arm64 ;;
    x86_64) name=t3-frontend-darwin-amd64 ;;
    *) exit 1 ;;
  esac
  if [ "$(sysctl -n hw.optional.arm64 2>/dev/null || true)" = 1 ]; then
    name=t3-frontend-darwin-arm64
  fi
  curl -fsSL --retry 3 "$base/SHA256SUMS" -o SHA256SUMS
  expected=$(awk -v name="$name" '$2 == name {print $1}' SHA256SUMS)
  test "${#expected}" -eq 64
  curl -fsSL --retry 3 "$base/$name?sha256=$expected" -o t3-frontend
  printf '%s  t3-frontend\n' "$expected" | shasum -a 256 -c -
  chmod 700 t3-frontend
  ./t3-frontend version
  test "$(./t3-frontend deployment-protocol)" = 1
  ./t3-frontend lan adopt
)
```

核对更新器版本与发布说明中的构建提交一致。确认原三个用户任务、共享前端目录、证书、订阅数量和事件流状态。可重复运行 `"$tmp/t3-frontend" lan adopt`。预览不会执行 nginx -t、重载或写入接管记录。只做兼容性复核时到此结束。

对于原有双监听站点，检查同一 TLS 端口的回环和本机明确 IPv4 地址，核对实际进程的全部监听。使用原 HTTPS 主机名逐个比较站点证书、首页和 Worker。推送上游取自原 serve 目录中的配置，桌面上游按其中指定的运行记录或固定回环地址复核。仅 HTTPS 常驻任务可以在 KeepAlive 为 true 时省略 RunAtLoad。保留原 plist、相对配置名和 -e stderr 日志策略。原有网段和合并代理路由原样保留，不套用新机模板。无法验证的加载参数、绑定或代理规则会阻止接管。

### 确认启用后

预览通过后，确认桌面版本对应的 `vX.Y.Z-custom` 发布包含 `t3code-web.zip`、`t3code-web-push.zip`、`update-frontend.sh` 和 `t3code-deployment.json`。以发布说明和清单中的实际构建提交、文件大小及摘要为准。旧 Git 标签可能指向更早的提交。缺件或摘要不符时等待发布完成。

明确同意接管后再执行下列命令。`install --binary-only` 仅替换更新器，保留现有登录及每小时任务。如果旧工具已自行升级，**下一次运行**才使用新逻辑。遇到更新锁占用时等待本轮结束，不要删除锁文件。

```sh
up="$HOME/.t3/frontend-updater/t3-frontend"
(
  set -eu
  test -n "$tmp"
  test "$("$tmp/t3-frontend" deployment-protocol)" = 1
  if ! cmp -s "$tmp/t3-frontend" "$up"; then
    "$tmp/t3-frontend" install --binary-only
  fi
  test "$("$up" deployment-protocol)" = 1
  "$up" lan adopt --apply
  "$up" update
  "$up" status
)
```

首次成组更新可能短暂停止推送实例并切换到正式服务包。保留原 Node 路径和私密目录。核对运行版本、单实例、回环健康、事件流、订阅数和 HTTPS 后，再执行一次 `"$up" check` 和 `"$up" status`，确认无变化时没有重启。需要撤回已完成的成组更新且有上一组可用时执行 `"$up" rollback`，不要恢复旧订阅文件。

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
- 回滚和断电恢复只切代码与必要配置。保留 PUSH_STATE 下的最新数据，绝不把旧 subscriptions.bin 复制回去。手动回滚按完整清单暂停自动重装，新的清单或主动 update 可重试。历史发布缺少服务包、资产上传中、桌面版本变化或摘要不符时保留原版。

### 自动清理

登录、每小时检查和手动更新共用原来的更新锁。更新器通过启动检查后保留上一份程序。受管站点通过 HTTPS、首页、Worker 以及已启用的推送进程、事件流和订阅检查，且切换事务完成后，前端和推送服务各保留当前版及最近一个不同的版本。只更新其中一项会保留另一项的上一版。`rollback` 仍然按整组回滚。

切换推送服务前会在实际 `serve` 数据目录旁的 `.t3-private-backups/` 创建离线快照。复制和校验完成后才计入，保留该目录最近两份可识别的完整快照。旧格式快照只在配置与当前一致、关键文件可确认时纳入。更新失败或事务未完成时暂缓清理，下一次健康检查成功后会重试，即使没有新版本也会执行。

更新器在自己的目录用 `retention.json` 记录受管路径和摘要，首次运行沿用原部署记录。不扫描删除未登记的旧代码、手工备份或测试环境。遇到本地改动、符号链接或无法确认归属的目录会保留原件，因此磁盘上可能多于两份。清理失败时查看手动命令输出或更新器目录的 `check.log`，核对权限和本机改动。不要删除部署记录或用快照覆盖当前订阅。

## 真机验收

登录重启一次，先不启动桌面，核对单实例和等待状态，再启动桌面确认事件流恢复。检查原站点地址、配对、偏好、订阅数量、Worker、其他会话和草稿。验证 iPad 在限定网络换 IP 后仍可用，未配对设备和跨源请求仍受限。间隔至少 10 秒点两次「测试 Web Push」，记录不同的脱敏消息编号、Worker 回执、通知中心与声音。HTTP 201 只表示网关接受。再分前台、后台、锁屏待挂起和划掉应用，用真实会话完成和审批或输入事件核对去重、点击回到目标会话、重开后订阅状态。不要用本地「测试通知」代替远程投递。
