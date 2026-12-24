# ModAVDRemote

**简体中文** | [English](README.en.md)

[ModAVD](https://github.com/ModAVD/ModAVD) 的远程访问模块：手机和电脑不在同一个网络时，也能用手机浏览器查看电脑上的实例。

ModAVD 自己只支持同一局域网里的手机。这个模块不随 ModAVD 发布，**这里只有源码，没有编译好的文件**：需要的人自己构建，再导入到管理器。

- 只支持 64 位（x64）Windows，需要带有「远程访问模块」导入功能的 ModAVD 管理器。
- 通过模块连接的手机**只能查看画面**，不能点按、打字或开关机。
- 网络部分用的是 [Tailscale](https://github.com/tailscale/tailscale) 的开源库，需要你自己的 Tailscale 账号。

## 两种用法

| | 组网（默认） | 公网（要另外打开） |
|---|---|---|
| 谁能打开配对页 | 只有登录了你自己账号的设备 | 任何人 |
| 手机上要装什么 | Tailscale 应用，并登录同一个账号 | 不用装 |
| 网址 | `http://100.x.y.z:20080` | `https://<名称>.<你的网络>.ts.net` |
| 要在 Tailscale 后台设置 | 不用 | 要，见下文 |

不确定用哪种，就用组网。

中国大陆：Tailscale 没有大陆的中继服务器，能不能连上、速度如何，和运营商有关。大陆的 App Store 没有它的官方应用。

## 构建

1. 安装 [Go](https://go.dev/dl/) 1.27.4 或更新的版本，以及 Git。
2. 在 PowerShell 里运行：

   ```powershell
   git clone https://github.com/ModAVD/ModAVDRemote.git
   cd ModAVDRemote
   .\build.ps1
   ```

   第一次要下载依赖，需要几分钟。完成后得到 `out\modavd-remote.exe`，约 23 MB。

只使用自己构建的文件，不要使用别人给你的：它会以你的 Windows 用户的权限运行。

## 设置和导入

1. 登录一次。运行后会显示一个网址，在浏览器里打开并登录：

   ```powershell
   .\out\modavd-remote.exe login
   ```

   电脑在你的 Tailscale 网络里叫 `modavd`。想换名称，加上 `--name 名称`（小写字母、数字和 `-`）。

2. 在管理器里打开「组件」，在「远程访问模块」一行点击「选择文件…」，选择 `out\modavd-remote.exe`。
3. 打开「手机访问」，开启「使用远程访问模块」。
4. 在手机上打开 Tailscale 应用，登录同一个账号并连接。
5. 在「手机访问」的「网络」里选择「私有网络」，用手机扫描二维码。
6. 电脑和手机上会显示同一个两位数字，核对后在电脑上点击「允许查看」。

`out\modavd-remote.exe` 请留着，以后修改设置和退出登录还要用它。每次重新构建后都要重新导入。

## 打开公网访问

打开后，互联网上的任何人都能打开配对页（没有配对的看不到实例）。只在需要时打开。

1. 在 Tailscale 后台的 DNS 页打开 MagicDNS 和 HTTPS 证书，并在访问控制（Access controls）里允许 Funnel：

   ```json
   "nodeAttrs": [{ "target": ["autogroup:member"], "attr": ["funnel"] }]
   ```

2. 在管理器里关闭「使用远程访问模块」，然后运行：

   ```powershell
   .\out\modavd-remote.exe public on
   ```

3. 重新开启「使用远程访问模块」，再开启「允许从公网连接」。第一次要申请证书，可能需要几分钟。

设备名称和你的网络名会出现在公开的证书记录里，所以默认名称不带电脑的信息。Tailscale 对公网流量有带宽限制，没有公布具体数字。连续 7 天没有手机从公网连接，管理器会自动关闭公网访问。不再需要时运行 `public off`。

## 它做什么，不做什么

- 由管理器启动，关闭「手机访问」或退出管理器时结束。不装驱动和服务，不需要管理员权限，也不开机自启。
- 和管理器之间只有启动时交给它的管道，手机的请求从这里转给管理器。谁能连接、能看什么，全部由管理器决定。
- 不在电脑的网卡上开放 TCP 端口。Tailscale 的库会用一个 UDP 端口和你的其他设备直接连接，内容是加密的，Windows 防火墙可能会询问；不允许时通常也能用，只是可能要经过中继。
- 不请求路由器开放端口，不向 Tailscale 上传运行日志。
- 组网时只接受你自己账号的设备，同一网络的其他成员、别人共享给你的设备都会被拒绝。
- 公网访问的加密在你的电脑上结束，中继服务器看不到内容。
- 登录状态和密钥存在 `%LOCALAPPDATA%\ModAVDRemote`，没有另外加密，能读取你的 Windows 用户文件的程序也能读取它们。

## 不再使用

1. 在管理器的「组件」里移除远程访问模块。经它配对的手机会一起移除。
2. 退出网络并删除电脑上的密钥：

   ```powershell
   .\out\modavd-remote.exe logout
   ```

## 遇到问题

| 管理器显示 | 怎么办 |
|---|---|
| 模块尚未完成设置 | 先运行 `login`，再重新开启 |
| 模块的登录已失效 | 在管理器里关闭模块，重新运行 `login` |
| 模块无法连接网络 | 检查电脑能不能上网，以及能不能打开 Tailscale 的网站 |
| 无法开启公网访问 | 检查上面的 Tailscale 后台设置，模块每分钟重试一次 |
| 模块已在其他位置运行 | 同一个 Windows 用户只能运行一份，关闭另一份 |
| 此模块的接口版本是…… | 更新源码（`git pull`），重新构建并导入 |

其他问题请到 [ModAVD 的 issues](https://github.com/ModAVD/ModAVD/issues) 反馈。

## 开发

和管理器的约定写在 [`internal/manager/manager.go`](internal/manager/manager.go) 开头，管理器一侧在 ModAVDManager 的 `internal/ui/API.md`。测试在本机搭一个假的 Tailscale 网络，不需要账号：

```powershell
go vet ./...
go test ./...
```

## 许可证

[AGPL-3.0-or-later](LICENSE)。使用的第三方代码见 [NOTICE](NOTICE)。
