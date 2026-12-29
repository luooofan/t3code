# T3 Code 定制前端更新器

仅使用桌面前端时，每台电脑只安装一次。前端按**本机桌面版**匹配，更新器独立升级。无需 Go、Node.js、Python 或 GitHub 登录。所有改动都在当前用户下完成，不修改官方应用或 T3 Code 的设置、数据库。

只在信任此仓库的前提下安装。安装命令会执行本仓库的脚本，更新器和自定义前端也会自动获取此仓库后续发布的代码。SHA-256 校验能发现下载损坏和发布期间的文件不一致，不能防止发布者账户被接管。

Mac 可额外选择[管理局域网 HTTPS 和 Web Push](LAN.md)。已有站点先执行 `lan adopt` 预览。接管后，更新和回滚会同时管理一组经过验证的发布资产，不再用下面的单包规则。

## 首次安装

先安装并成功打开一次 [官方稳定版桌面应用](https://github.com/pingdotgg/t3code/releases/latest)。以日常使用 T3 Code 的用户运行对应命令。不要用 sudo 或管理员账户。

**macOS 和 Linux** 在终端运行

```sh
curl -fsSL https://github.com/luooofan/t3code/releases/download/frontend-updater/install.sh | sh
```

**Windows** 在本机 PowerShell 运行，使用 WSL 的用户也在 Windows 端安装

```powershell
irm https://raw.githubusercontent.com/luooofan/t3code/custom/actions/frontend-updater/install.ps1 | iex
```

看到安装成功后，在 T3 Code 中打开 **View → Use Custom Frontend…**，粘贴命令输出的绝对目录并确认信任。Windows 和 Linux 可按 **Alt** 显示菜单。默认目录为用户主目录下的 `.t3/custom-frontend`。桌面应用会记住它，后续替换会自动重新加载，未生效时重启应用。

**从旧 Mac 更新器迁移**。先暂停旧 Agent 建立的定时任务，保留脚本和前端目录。运行上面的命令。如果之前已选择 `~/.t3/custom-frontend`，无需再选择，首次接管时会保留旧前端作为上一版。原先若选择了其他目录，请改选新目录一次。确认成功后再移除旧任务。新安装器不会猜测、删除旧任务或修改其他目录。不要让两个更新器同时写同一个目录。

## 系统和安装方式

各平台均提供 x64 和 ARM64 二进制。更新器先读取 `~/.t3/userdata/server-runtime.json`，核对进程仍在运行且启动的是桌面版内置后端，才使用其中的 `serverVersion`。独立 CLI、开发服务器和托管服务不参与匹配。使用自定义 `T3CODE_HOME` 时，在安装前设置同一环境变量，安装器会为后台检查保存它。

桌面版未运行或无法核实进程时，更新器查询下表中的本机安装信息。若发现多个不同版本，请打开目标桌面应用后再检查，或使用一次性的 `update --version X.Y.Z`。新版桌面已停止刷新 `desktop-last-started-version`。仅当没有可用的运行和安装信息、没有更新的运行记录或桌面跟踪日志，且不会改变已装前端版本时，才兼容旧记录。

| 平台    | 桌面安装方式                                                                 | 后台检查                                                                                          |
| ------- | ---------------------------------------------------------------------------- | ------------------------------------------------------------------------------------------------- |
| macOS   | DMG、解压的 .app、Homebrew Cask。读取系统和用户 Applications 下的 Info.plist | 用户 LaunchAgent，登录时和每小时                                                                  |
| Windows | 官方 EXE、WinGet、Scoop。读取常见安装目录中的 EXE 产品版本                   | 任务计划程序中的 T3 Custom Frontend，登录时和每小时                                               |
| Linux   | .deb 和 AUR 查询 dpkg-query 和 pacman，AppImage 和 Nix 检查运行中的桌面应用  | systemd 用户定时器，用户服务启动后和每小时。无用户服务时使用 XDG 桌面自启动，下次登录后每小时检查 |

- 使用 AppImage、Nix 或非标准安装路径时，请在检查期间保持桌面应用运行。AUR、Nix 等仍由各自的包管理器升级。更新器不负责升级官方应用。
- 仅支持带有 **Use Custom Frontend…** 的桌面稳定版。独立 CLI、浏览器、移动端不能直接选择这个目录。Nightly、预览版和没有匹配 Release 的历史版本不会回退到其他版本。
- macOS 和 Linux 需要 curl 及 shasum 或 sha256sum。Windows 需要 PowerShell 和任务计划程序。企业设备如果禁止未签名程序或创建计划任务，请联系管理员批准，或在允许的用户调度器中运行下方的 `check`。无 systemd 且不支持 XDG 自启动的 Linux 桌面同样可这样配置。
- 安装命令使用正常的用户目录。请将前端和更新器放在同一块本地磁盘，避免符号链接、网络盘及权限受限的目录。建议预留至少 1.5 GB。

## 检查、更新和回滚

先在终端设置本次会话的命令路径。macOS 和 Linux 使用

```sh
up="$HOME/.t3/frontend-updater/t3-frontend"
"$up" status
"$up" update
```

Windows PowerShell 使用

```powershell
$up = "$HOME\.t3\frontend-updater\t3-frontend.exe"
& $up status
& $up update
```

把上面最后一行的 `update` 替换为需要的操作。

| 操作                      | 用途                                                                       |
| ------------------------- | -------------------------------------------------------------------------- |
| `status`                  | 查看更新器构建、桌面版本、已装版本、上一版、SHA-256 及最近一次后台日志     |
| `check`                   | 按定时任务的规则检查，结果写入更新器目录的 `check.log`                     |
| `update`                  | 立即检查更新器和前端，允许重新安装手工回滚的构建                           |
| `update --version 0.1.16` | 检测异常时指定一次桌面版本，不会永久锁定版本                               |
| `rollback`                | 换回上一版。自动检查暂时跳过刚撤回的同一版本及哈希，直到发布变化或手动更新 |
| `install`                 | 重新注册定时任务并检查更新                                                 |
| `uninstall`               | 停止后续自动检查，保留目录以免桌面应用找不到前端                           |

**GitHub API 限流**。如果本机已用 GitHub CLI 登录 github.com，更新器会通过 `gh auth token --hostname github.com` 读取当前凭证。凭证仅在进程内使用，只发给本仓库的 HTTPS Release 元数据接口。下载、重定向和日志都不携带凭证。未安装 CLI、未登录、读取超时或凭证返回 401 时仍可匿名检查。若匿名请求遭到限流，可用 `gh auth login --hostname github.com` 登录后再运行 `update`。

**自动清理**。前端和更新器各保留当前版和上一版，分别通过前端文件校验和程序启动检查后轮换。重复安装相同的更新器会保留原来的上一版。已接管的 Mac 还会在站点健康检查通过后[清理旧推送版本和私密快照](LAN.md#自动清理)，沿用登录和每小时任务。

**已装旧版**。旧更新器会在下一次成功检查时从原有的 `frontend-updater` 标签升级自身，之后一次检查才会使用新逻辑。若旧程序一直返回 403，可等待匿名额度恢复，或重新运行上方安装命令。无需重新选择同一个前端目录。

**版本还没跟上**。先看 `status`，确认桌面版本正确。检查 [自动迁移](https://github.com/luooofan/t3code/actions/workflows/custom-frontend-sync.yml) 和 [Releases](https://github.com/luooofan/t3code/releases)。云端和本地各自每小时检查一次，发布时间和设备检查时间之间可能有延迟。若出现 404，请等待对应版本发布。网络或 API 限流错误会在下一轮重试。若旧前端与新版桌面不兼容，可先从 View 菜单切回内置前端，匹配版本可用后重新选择目录。

**安装失败**。检查磁盘空间和权限，关闭占用文件的程序再重试。重新运行安装命令可以修复更新器。旧版脚本留下的目录无法识别时，请先备份并移走该目录，再执行更新。macOS 可检查 `launchctl print gui/$(id -u)/com.luooofan.t3-frontend`，Linux 可检查 `systemctl --user status t3-frontend.timer` 或 `~/.config/autostart/t3-frontend.desktop`，Windows 可在任务计划程序里手动运行任务。

**完全卸载**。先在 View 菜单恢复内置前端，再执行 `uninstall`。确认不再需要备份后，可删除主目录下的 `.t3/frontend-updater` 和 `.t3/custom-frontend` 两个目录。保留 `.t3` 下的其他内容。

## 维护和恢复机制

[发布工作流](../.github/workflows/frontend-updater.yml) 启用时，向 `custom/actions` 推送本目录或工作流的改动会触发测试和发布。停用后重新启用不会补跑之前的推送。旧更新器始终检查独立的 [frontend-updater](https://github.com/luooofan/t3code/releases/tag/frontend-updater) 标签。它标为预发布，避免占用前端的 Latest。每次检查分别比较更新器和 `vX.Y.Z-custom/t3code-web.zip` 的 GitHub SHA-256。同版本重发也会更新。新更新器通过启动检查后替换旧程序，下一次运行生效。

前端在隔离目录校验下载长度、SHA-256、ZIP 路径和 CRC、根目录入口及引用的主要静态文件。macOS 和 Linux 通过系统原子交换目录，文件系统不支持时会停止并保留原版。Windows 不支持非空目录原子交换，使用可恢复的分步改名，可能有短暂空档。安装后校验失败会尝试立即换回旧目录。运行时界面或功能异常需要使用 `rollback` 或恢复内置前端，更新器无法判断交互是否正常。
