# MTUN 内网穿透 · 客户端

MTUN 的客户端程序：安装在内网设备上（Windows / Linux），把本机端口发布到公网服务端，并提供本机 Web 控制台。

- 无需公网 IP、无需路由器端口映射
- 接入服务端时，**有密码直接用；没密码可受限接入，管理员批准后自动开放规则权限**
- 本机控制台（默认 `127.0.0.1:10005`）：状态、服务端、端口转发、网络、版本更新
- 接入密码由服务端分配，本机「服务端」页可随时查看（次数不限）
- 换设备只填同一个接入密码即可，服务端会自动同步原来的转发规则

> 服务端请到 [mtun-remote-server](https://github.com/zhangsong-08/mtun-remote-server) 下载部署。

---

## 一、安装

### Windows（推荐）

管理员 PowerShell：

```powershell
curl.exe -fsSL https://raw.githubusercontent.com/zhangsong-08/mtun-remote-client/main/scripts/install-client.ps1 -o install-client.ps1
powershell -NoProfile -ExecutionPolicy Bypass -File .\install-client.ps1
```

逐项询问：服务端地址、接入密码、节点名称、安装目录、面板地址、面板密码、版本、下载源，**回车即用默认值**。
服务端地址与接入密码可以留空：先把本机控制台装好，再打开 `http://127.0.0.1:10005`
在「服务端」页填写地址与接入密码，无需重新安装。

```powershell
# 完全留空：只装控制台，稍后在网页里添加服务端
powershell -File .\install-client.ps1

# 不填密码：安装后尝试无密码受限接入
powershell -File .\install-client.ps1 -Server 1.2.3.4:10000

# 一次性给全参数，不询问
powershell -File .\install-client.ps1 -Server 1.2.3.4:10000 -Key '接入密码' -Node office-pc -Yes

# 离线安装
powershell -File .\install-client.ps1 -LocalFile .\mtun-windows-amd64.exe -Server 1.2.3.4:10000

# 卸载
powershell -File .\install-client.ps1 -Uninstall
```

默认安装到 `C:\Program Files\mtun-client`（非管理员为 `%USERPROFILE%\mtun-client`），并注册开机自启。

### Linux

```bash
curl -fsSL https://raw.githubusercontent.com/zhangsong-08/mtun-remote-client/main/scripts/install-client.sh -o install-client.sh
sudo bash install-client.sh
```

```bash
sudo bash install-client.sh -s 1.2.3.4:10000            # 不填密码，启动后尝试受限接入
sudo bash install-client.sh -s 1.2.3.4:10000 -k '密码' -n nas -y
sudo bash install-client.sh -s 1.2.3.4:10000 -k '密码' --panel 0.0.0.0:10005 -y
sudo bash install-client.sh -u
```

安装到 `/opt/mtun-client`，注册 systemd 服务 `mtun-client`。

### 手动运行

```bash
mtun default client > client.yaml
mtun connect -c client.yaml -server 1.2.3.4:10000        # 不带 -key 则自动申请
mtun client -c client.yaml
```

打开 `http://127.0.0.1:10005`。

---

## 二、两种接入方式

### 1. 有接入密码（直接接入）

密码由服务端管理员提供。填写后立即建立 TLS 连接并上线。

```bash
mtun connect -c client.yaml -server 1.2.3.4:10000 -key '接入密码'
```

也可以只在本机控制台「服务端」页填写，保存后自动重连。

### 2. 没有密码：受限接入

不填密码启动或保存后，客户端会尝试无密码接入：

1. 服务端允许时，控制台显示 **已连接（待授权）**：节点已经上线，但不能创建端口转发规则
2. 服务端管理员在「加密 → 无密码接入授权」看到你，点「同意」
3. 服务端生成该节点独立密码并直接下发，客户端自动保存并重连，随后即可创建规则，**无需再输入任何密码**
4. 若管理员点「拒绝」，或服务端已禁止无密码接入，控制台会显示 **拒绝接入** 及原因

「添加规则」表单在待授权期间会锁定，直接调用 API 也会被拒绝。

### 3. 查看当前密码 / 换设备

- 「服务端」页点 **查看当前密码**：显示本机保存的接入密码，可复制，不限次数。
- 换设备时只需在新设备填写相同密码：服务端不会断开旧设备，只记一条复用提醒；新设备没有规则时，服务端会把原节点的转发规则同步过来。

---

## 三、发布本机服务

客户端控制台「端口转发」新增规则：公网端口 `10180` → `127.0.0.1:80`，协议 `tcp`/`http`。

```bash
mtun rule add -c client.yaml -name web -listen 10180 -target 127.0.0.1:80
mtun rule list -c client.yaml
mtun rule delete -c client.yaml -name web
```

之后访问 `http://服务端IP:10180` 即到达本机 80 端口。端口留空时由服务端自动分配（默认段 `10010-20000`），手动填写可填 10000-65535；公网访问仍需服务端防火墙放行。

常见用法：

| 目标 | listen | target |
| --- | --- | --- |
| 远程桌面 | 10190 | `127.0.0.1:3389` |
| NAS 管理页 | 10181 | `127.0.0.1:5000` |
| SSH | 10122 | `127.0.0.1:22` |
| 摄像头 / NVR | 10182 | `127.0.0.1:8000` |

---

## 四、控制台

| 页面 | 作用 |
| --- | --- |
| 概览 | 连接状态、节点 ID、覆盖 IP、连接时长、规则状态 |
| 服务端 | 服务端地址与接入密码（留空密码 = 受限接入） |
| 端口转发 | 增删改本机发布规则；勾选后可批量删除 |
| 网络 | 可见的其他节点与共享规则；组网状态、虚拟 IP 与「允许访问局域网」开关 |
| 版本更新 | 一键升级并自动重启 |

### 异地组网（可选）

在控制台「网络」页打开「启用异地组网」开关（等价于写入 `client.yaml` 的 `mesh.enabled: true`，
无需重启进程），本机会获得服务端分配的虚拟 IP（`100.64.x.x`），可直接用该 IP 访问其他节点；
关闭开关会立即释放虚拟网卡。服务端关闭组网时，本机即使开着开关也不会建卡。需要虚拟网卡权限：

- Linux：进程需 root 或 `CAP_NET_ADMIN`（需要 `/dev/net/tun`，并调用 `ip` 命令）
- Windows：以管理员身份运行即可，`wintun.dll` 已内置并在首次启用组网时释放到
  `%LOCALAPPDATA%\mtun\wintun\amd64\`（或 `arm64\`）；如需替换版本，把 `wintun.dll` 放到
  `mtun.exe` 同目录即可优先使用

不满足条件时只关闭组网，端口转发与控制台照常工作；控制台「网络」页会显示「网卡不可用」及原因。
「允许访问局域网设备」开关本期只做声明与上报，数据面暂不把流量转发到本机内网。

---

## 五、命令行

```bash
mtun status  -c client.yaml        # 连接状态与规则
mtun watch   -c client.yaml        # 实时刷新
mtun connect -c client.yaml -server 1.2.3.4:10000 [-key 密码]
mtun rule add|list|delete -c client.yaml ...
mtun passwd  -c client.yaml        # 本机面板登录密码
mtun backup  -c client.yaml -o client-backup.json   # 导出配置与接入密码
mtun restore -c client.yaml -f client-backup.json   # 覆盖恢复，重启后生效
mtun update  [-check] -c client.yamlmtun version
```

---

## 六、常见问题

**一直显示「已连接（待授权）」**
服务端管理员还没批准规则权限。若显示「拒绝接入」，说明管理员拒绝了申请或已关闭「允许无密码接入」，请填写接入密码。

**提示「接入密码不匹配」**
密码不对，或服务端已为你的节点重置了独立密码。可在服务端「加密」页查看状态并重新生成，或清空密码改走申请流程。

**连接失败**
确认服务端地址是 `IP:10000`、本机可访问；确认服务端版本 ≥ v0.5.0（新旧版本不能混连）。

**面板打不开**
控制台只监听 `127.0.0.1`；本机可用 `mtun web` 打开，远程请用 SSH 隧道或安装时加 `--panel 0.0.0.0:10005`。

**Linux 自启**
`systemctl status mtun-client`、`journalctl -u mtun-client -n 100 --no-pager`。

---

## 七、从源码构建

需要 Go 1.26+：

```bash
git clone https://github.com/zhangsong-08/mtun-remote-client.git
cd mtun-remote-client
CGO_ENABLED=0 go build -trimpath -ldflags "-s -w \
  -X mtun/internal/version.Version=v0.6.0 \
  -X mtun/internal/version.Repo=zhangsong-08/mtun-remote-client" \
  -o mtun ./cmd/mtun
```

---

## License

MIT © 2026 song08
