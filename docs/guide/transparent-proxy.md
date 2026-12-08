---
description: 使用 eBPF 接管流量，配置共享网络、分应用代理与多用户应用策略。
---

# 透明代理与分应用策略

NetProxy 使用 sing-box 的 eBPF 入站接管本机或共享网络流量。

入站参数保存在 [inbound.json](/config/inbound)。服务状态中的 `configured_backend` 恒为 `ebpf`，`active_backend` 是确认过的实际实例，未确认时为 `null`。

## eBPF 数据路径

| 数据路径 | 默认实现 | 作用 |
|---|---|---|
| 本机 | `cgroup` | 在 socket 阶段接管本机 TCP/UDP |
| 共享网络 | `socket_assign` | 将指定下游接口的 TCP/UDP 分配给透明监听器 |

两条路径由独立开关控制，可以只开启其中一条，也可以同时开启。管理器分别提供数据平面选择：本机可选 `socket_assign`、共享网络可选 `packet_rewrite`，两者都需要网络命名空间、veth 与透明 socket 或以太网帧等额外能力。缺少能力时不会自动回退。两条路径可以分别控制 DNS、IPv6、私网绕过、目标端口和筛选条件。

省略或留空 `data_plane` 时，NetProxy 按路径投影为默认值（本机 `cgroup`、共享网络 `socket_assign`），并在运行时显式输出；已有显式选择保持不变。旧本机 `tc` 不再支持，会明确拒绝，不自动转换。详见 [eBPF 原生参数](/config/ebpf)。

## 分应用代理

应用代理默认关闭。在管理器「设置 → 入站设置 → 应用代理」选择黑名单或白名单，再勾选应用；模式与搜索框固定在列表上方。

管理器按 Android 用户分别显示应用。保存项必须是：

```text
<用户ID>:<包名>
```

例如主用户与用户 10 的同一个应用是两个条目：

```text
["0:com.example.app", "10:com.example.app"]
```

- **黑名单**：名单内应用绕过代理。
- **白名单**：只有名单内应用进入代理，不自动加入 UID 0；空名单不会变为全量接管。

模块不会持久化 UID。每次生成运行时配置时，Go 组件通过 Android package service 按用户查询当前 UID，因此应用重装、分身变化或 UID 变化后，重启核心即可重新解析。

共用策略保存在 `inbound.json` 的 `app`，只筛选 eBPF 本机路径的应用；运行时有效策略变化自动应用。原生 UID 筛选可同时使用，排除优先；原生 package/user 筛选不能与共用策略混用。仅启用 eBPF 共享路径时不查询应用 UID，本机 UID 名单不筛选热点客户端。

系统 DNS、DownloadManager、isolated process 或 SDK sandbox 代发的流量可能属于其他 UID，不能只凭前台应用包名推断。

## 共享网络

eBPF 启用共享网络后，`shared.interface` 至少填写一个实际下游接口，例如设备热点接口。可继续按来源 CIDR 或 MAC 地址限制哪些下游设备进入代理。eBPF 不创建热点，也不代替系统共享服务。

接口名由设备和厂商决定，不能把示例值当作所有设备的固定名称。先查看当前热点或 LAN 接口，再填写配置。

共享接口成为默认上游时，默认暂停该接口的共享挂载。仅单接口网关需要时，才在“高级设置”开启 `shared.default_interface`（默认关闭），允许已配置接口继续接管来自其他设备的流量；它不会自动开启转发、NAT 或热点。要求与限制见 [默认上游接口](/config/ebpf#默认上游接口-高级)。

## eBPF 能力探测

模块直接调用 sing-box 内置探测，不再携带 `bpftool`：

```sh
su -c '/data/adb/modules/netproxy/netproxyctl ebpf status configured'
su -c '/data/adb/modules/netproxy/netproxyctl ebpf status all --raw'
```

默认输出面向用户的诊断；`--raw` 显示核心原始结果。探测不会挂载程序或修改实际流量。

此命令只诊断 eBPF，不代表服务是否已实际接管。详细字段见 [eBPF 原生参数](/config/ebpf)；实际接管状态通过配置检查、服务状态与核心日志确认。
