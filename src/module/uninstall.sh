#!/system/bin/sh
#######################################
# 文件: uninstall.sh
# 功能: 模块卸载清理脚本，由 Magisk/KernelSU/APatch 在卸载模块时执行，
#       优雅停止 sing-box，使 eBPF 程序、Map、TC 挂载与本地路由正常释放。
# 用法: 由管理器在卸载时自动调用，无需手动执行。
#######################################

readonly MODDIR="$(cd "$(dirname "$0")" && pwd)"
readonly PARENT_DIR="$(dirname "$MODDIR")"

#######################################
# 校验指定 PID 的 cmdline 是否属于目标可执行路径。
# 参数: $1 PID，$2 目标路径子串。
# 返回: 0=匹配，1=不匹配或进程不存在。
#######################################
matches_proc_cmdline() {
  local pid="$1" needle="$2"
  [ -n "$pid" ] && [ -r "/proc/$pid/cmdline" ] || return 1
  tr '\0' '\n' < "/proc/$pid/cmdline" 2> /dev/null | grep -Fq -- "$needle"
}

#######################################
# 优雅停止并清理卸载前残留的后台 Worker 进程和状态。
# 参数: 无
# 返回: 始终返回 0。
#######################################
stop_worker_processes() {
  local pid_file pid waited
  [ -d /dev/netproxy ] || return 0
  for pid_file in /dev/netproxy/*worker.pid; do
    [ -f "$pid_file" ] || continue
    pid="$(cat "$pid_file" 2> /dev/null || true)"
    case "$pid" in
      ''|*[!0-9]*) pid='' ;;
    esac
    if matches_proc_cmdline "$pid" "$MODDIR/bin/netproxyctl"; then
      kill -TERM "$pid" 2> /dev/null || true
      waited=0
      while [ "$waited" -lt 2 ] && matches_proc_cmdline "$pid" "$MODDIR/bin/netproxyctl"; do
        sleep 1
        waited=$((waited + 1))
      done
      if matches_proc_cmdline "$pid" "$MODDIR/bin/netproxyctl"; then
        kill -KILL "$pid" 2> /dev/null || true
      fi
    fi
    rm -f "$pid_file" "$pid_file.lock" 2> /dev/null || true
  done
  rm -rf /dev/netproxy/*worker.pid.lock /dev/netproxy/.worker-lock-* 2> /dev/null || true
}

#######################################
# 若主控二进制缺失或停止失败，兜底向残留 sing-box 发送 SIGTERM。
# 参数: 无
# 返回: 始终返回 0。
#######################################
stop_residual_core() {
  local pids="" pid proc_dir waited remaining alive
  if command -v pidof > /dev/null 2>&1; then
    for pid in $(pidof sing-box 2> /dev/null || true); do
      if matches_proc_cmdline "$pid" "$MODDIR/bin/sing-box"; then
        pids="$pids $pid"
      fi
    done
  else
    for proc_dir in /proc/[0-9]*; do
      [ -r "$proc_dir/cmdline" ] || continue
      pid="${proc_dir#/proc/}"
      if matches_proc_cmdline "$pid" "$MODDIR/bin/sing-box"; then
        pids="$pids $pid"
      fi
    done
  fi
  [ -n "$pids" ] || return 0
  for pid in $pids; do
    kill -TERM "$pid" 2> /dev/null || true
  done
  waited=0
  remaining="$pids"
  while [ "$waited" -lt 3 ] && [ -n "$remaining" ]; do
    alive=""
    for pid in $remaining; do
      if matches_proc_cmdline "$pid" "$MODDIR/bin/sing-box"; then
        alive="$alive $pid"
      fi
    done
    remaining="$alive"
    [ -n "$remaining" ] || return 0
    sleep 1
    waited=$((waited + 1))
  done
  for pid in $remaining; do
    if matches_proc_cmdline "$pid" "$MODDIR/bin/sing-box"; then
      kill -KILL "$pid" 2> /dev/null || true
    fi
  done
}

# SIGTERM 关闭核心，由 eBPF 入站生命周期负责清理内核资源。
if [ -x "$MODDIR/netproxyctl" ]; then
  "$MODDIR/netproxyctl" service stop > /dev/null 2>&1 || true
fi
stop_residual_core

# 后台 Worker 独立于代理核心运行，卸载时单独停止。
if [ -x "$MODDIR/bin/netproxyctl" ]; then
  "$MODDIR/bin/netproxyctl" __internal worker stop \
    --module-dir "$MODDIR" > /dev/null 2>&1 || true
fi
stop_worker_processes

# 清理运行时状态、锁文件与可能残留的热更新临时目录。
rm -rf /dev/netproxy/subscriptions \
  /dev/netproxy/service.lock.flock \
  /dev/netproxy/telemetry.lock.flock 2> /dev/null || true
rmdir /dev/netproxy 2> /dev/null || true
if [ -n "$PARENT_DIR" ] && [ -d "$PARENT_DIR" ]; then
  rm -rf "$PARENT_DIR"/.netproxy.install-backup.* \
    "$PARENT_DIR"/.netproxy.template.* 2> /dev/null || true
fi
