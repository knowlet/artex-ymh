#!/usr/bin/env bash
# Sourced by update.sh and install.sh. Both publish the mutable artex-ymh:local
# tag on one Docker daemon. The lock is a running container on that daemon,
# named from docker info's ID. A network with no containers is not a lock:
# docker network prune deletes it while the build is still using the tag.
# Removal uses the container ID from the same inspect as the owner labels.

UPDATE_LOCK_ID=
UPDATE_LOCK_REAPER_ID=
UPDATE_LOCK_REAPER_WAIT=0

release_update_lock(){
  if [ -n "${UPDATE_LOCK_REAPER_ID:-}" ]; then
    docker rm -f "$UPDATE_LOCK_REAPER_ID" >/dev/null 2>&1 || true
    UPDATE_LOCK_REAPER_ID=
  fi
  if [ -n "${UPDATE_LOCK_ID:-}" ]; then
    docker rm -f "$UPDATE_LOCK_ID" >/dev/null 2>&1 || true
    UPDATE_LOCK_ID=
  fi
  if [ -n "${COMPOSE_PIN_DIR:-}" ]; then
    rm -rf "$COMPOSE_PIN_DIR"
    COMPOSE_PIN_DIR=
  fi
  COMPOSE_RESOLVED=
}

lock_host(){
  local id=
  if [ -r /etc/machine-id ]; then
    id=$(tr -d '[:space:]' < /etc/machine-id)
  elif [ -r /etc/hostid ]; then
    id=$(tr -d '[:space:]' < /etc/hostid)
  fi
  if [ -z "$id" ]; then
    id=$(hostname 2>/dev/null || true)
  fi
  printf '%s\n' "$id"
}

# pid:[inode] on Linux. "host" where the OS has no PID namespaces (macOS),
# so two local clients still share one namespace token.
lock_pidns(){
  if [ -e /proc/self/ns/pid ]; then
    readlink /proc/self/ns/pid 2>/dev/null || true
    return 0
  fi
  printf '%s\n' host
}

# Linux: field 22 of /proc/pid/stat (clock ticks since boot).
# macOS: ps lstart, because /proc is absent. Empty if neither works.
proc_starttime(){
  local pid=$1 stat rest value
  if [ -r "/proc/$pid/stat" ]; then
    stat=$(cat "/proc/$pid/stat") || return 0
    rest=${stat#*') '}
    value=$(printf '%s\n' "$rest" | awk '{print $20}')
    case "$value" in
      ""|*[!0-9]*) return 0 ;;
    esac
    printf '%s\n' "$value"
    return 0
  fi
  value=$(ps -p "$pid" -o lstart= 2>/dev/null | sed 's/^[[:space:]]*//;s/[[:space:]]*$//') || true
  [ -n "$value" ] || return 0
  printf '%s\n' "$value"
}

# Image that can stay running for the whole critical section. Compose
# resolves the postgres service image from .env and from service
# overrides. The shell variable POSTGRES_IMAGE is not that result: an
# override that exists only in .env still has to select the cached image
# instead of pulling the file's default.
# Prints the image, or returns 2 when the config or the pull fails.
# Callers invoke this from a command substitution, so a die here would
# not stop the script.
# Three lines: image, pull_policy, and whether the service has a build.
configured_postgres_spec(){
  local config
  config=$(docker compose config --format json) || return 2
  printf '%s\n' "$config" | python3 -c '
import json, sys
try:
    doc = json.load(sys.stdin)
except json.JSONDecodeError:
    sys.exit(1)
postgres = (doc.get("services") or {}).get("postgres") or {}
image = postgres.get("image") or ""
if not isinstance(image, str) or not image.strip():
    sys.exit(1)
policy = postgres.get("pull_policy") or ""
if not isinstance(policy, str):
    policy = ""
build = postgres.get("build")
flag = "yes" if build not in (None, "", {}, []) else "no"
sys.stdout.write(image.strip() + "\n" + policy.strip() + "\n" + flag + "\n")
' || return 2
}

configured_postgres_image(){
  local spec image
  spec=$(configured_postgres_spec) || return 2
  image=${spec%%$'\n'*}
  [ -n "$image" ] || return 2
  printf '%s\n' "$image"
}

# A scratch image that only runs /pause. It exists so lock acquisition does
# not pull, or build, the PostgreSQL image the installer has not created yet.
OFFLINE_LOCK_IMAGE=artex-ymh-lock:local

write_pause_binary(){
  python3 - "$1" <<'PY'
import struct, sys
path, arch = sys.argv[1], __import__("os").uname().machine
if arch in ("aarch64", "arm64"):
    # movz x8, #34; svc #0; b .-8  (pause loop)
    code = bytes([0x48, 0x04, 0x80, 0xD2, 0x01, 0x00, 0x00, 0xD4, 0xFE, 0xFF, 0xFF, 0x17])
    machine = 183
elif arch == "x86_64":
    # mov eax, 34; syscall; jmp .-9
    code = bytes([0xB8, 34, 0, 0, 0, 0x0F, 0x05, 0xEB, 0xF7])
    machine = 62
else:
    sys.exit(1)
entry = 0x400000 + 64 + 56
eh = struct.pack(
    "<16sHHIQQQIHHHHHH",
    b"\x7fELF" + bytes([2, 1, 1, 0]) + bytes(8),
    2, machine, 1, entry, 64, 0, 0, 64, 56, 1, 0, 0, 0,
)
ph = struct.pack("<IIQQQQQQ", 1, 5, 0, 0x400000, 0x400000, 64 + 56 + len(code), 64 + 56 + len(code), 0x1000)
with open(path, "wb") as handle:
    handle.write(eh + ph + code)
PY
}

ensure_offline_lock_image(){
  local dir
  if docker image inspect "$OFFLINE_LOCK_IMAGE" >/dev/null 2>&1; then
    return 0
  fi
  dir=$(mktemp -d "${TMPDIR:-/tmp}/artex-lockimg.XXXXXX") || return 1
  if ! write_pause_binary "$dir/pause"; then
    rm -rf "$dir"
    return 1
  fi
  chmod 755 "$dir/pause" || { rm -rf "$dir"; return 1; }
  cat > "$dir/Dockerfile" <<'EOF'
FROM scratch
COPY pause /pause
ENTRYPOINT ["/pause"]
EOF
  if ! docker build -t "$OFFLINE_LOCK_IMAGE" "$dir" >/dev/null; then
    rm -rf "$dir"
    return 1
  fi
  rm -rf "$dir"
  docker image inspect "$OFFLINE_LOCK_IMAGE" >/dev/null 2>&1
}

lock_image(){
  local spec image policy built
  spec=$(configured_postgres_spec) || return 2
  # read is a shell builtin. The installer fixture does not provide sed.
  IFS= read -r image <<EOF
$spec
EOF
  IFS= read -r policy <<EOF
${spec#*$'\n'}
EOF
  built=${spec##*$'\n'}
  [ -n "$image" ] || return 2
  if docker image inspect "$image" >/dev/null 2>&1; then
    printf '%s\n' "$image"
    return 0
  fi
  # A local Dockerfile with pull_policy never has no registry tag yet.
  # Pulling that tag aborts installation before the build that creates it.
  # The lock container uses its own image so acquisition does not wait on
  # the database image the installer is about to build.
  if [ "$policy" = "never" ] || [ "$built" = "yes" ]; then
    if ensure_offline_lock_image; then
      printf '%s\n' "$OFFLINE_LOCK_IMAGE"
      return 0
    fi
    docker compose build postgres >/dev/null || return 2
    if docker image inspect "$image" >/dev/null 2>&1; then
      printf '%s\n' "$image"
      return 0
    fi
    return 2
  fi
  docker pull "$image" >/dev/null || return 2
  printf '%s\n' "$image"
}

# Print the new container ID.
# 1: the name is already taken. Only this status is lock contention.
# 2: the image could not be pulled.
# 3: the container was created but did not start. It has been removed by ID.
# 5: create failed for a reason other than a name conflict.
# A stopped container is removed by docker container prune, and an unused
# network is removed by network prune, so the lock has to be running.
# docker run hides a start failure behind the same non-zero status as a
# name conflict, and can leave this process's labels on that name. Create
# and start are separate so a missing sleep does not wait on our own PID.
start_lock_container(){
  local name="$1" image id running start host pidns uid
  local err_dir create_err start_err create_status start_status create_msg
  image=$(lock_image) || return 2
  start=$(proc_starttime $$ || true)
  host=$(lock_host)
  pidns=$(lock_pidns)
  uid=$(id -u)
  err_dir=$(mktemp -d "${TMPDIR:-/tmp}/artex-lock.XXXXXXXX") || return 5
  create_err=$err_dir/create
  start_err=$err_dir/start
  create_status=0
  # piddir is the directory where deployment child PIDs are recorded. The
  # label is fixed at create time, so the directory already exists.
  if [ "$image" = "$OFFLINE_LOCK_IMAGE" ]; then
    id=$(docker create --name "$name" --network none --pull never --restart no \
        --label "artex.lock/pid=$$" \
        --label "artex.lock/start=$start" \
        --label "artex.lock/wall=$(date +%s)" \
        --label "artex.lock/host=$host" \
        --label "artex.lock/pidns=$pidns" \
        --label "artex.lock/uid=$uid" \
        --label "artex.lock/piddir=${COMPOSE_PIN_DIR:-}" \
        --entrypoint /pause \
        "$image" 2>"$create_err") || create_status=$?
  else
    id=$(docker create --name "$name" --network none --pull never --restart no \
        --label "artex.lock/pid=$$" \
        --label "artex.lock/start=$start" \
        --label "artex.lock/wall=$(date +%s)" \
        --label "artex.lock/host=$host" \
        --label "artex.lock/pidns=$pidns" \
        --label "artex.lock/uid=$uid" \
        --label "artex.lock/piddir=${COMPOSE_PIN_DIR:-}" \
        --entrypoint sleep \
        "$image" infinity 2>"$create_err") || create_status=$?
  fi
  if [ "$create_status" -ne 0 ]; then
    create_msg=$(cat "$create_err" 2>/dev/null || true)
    rm -rf "$err_dir"
    case "$create_msg" in
      *"already in use"*) return 1 ;;
    esac
    printf '%s\n' "$create_msg" >&2
    return 5
  fi
  if [ -z "$id" ]; then
    rm -rf "$err_dir"
    printf '%s\n' "docker create 没有返回容器 ID" >&2
    return 5
  fi
  start_status=0
  docker start "$id" >/dev/null 2>"$start_err" || start_status=$?
  if [ "$start_status" -ne 0 ]; then
    docker rm -f "$id" >/dev/null 2>&1 || true
    cat "$start_err" >&2
    rm -rf "$err_dir"
    return 3
  fi
  rm -rf "$err_dir"
  running=$(docker container inspect -f '{{.State.Running}}' "$id" 2>/dev/null || true)
  if [ "$running" != true ]; then
    docker rm -f "$id" >/dev/null 2>&1 || true
    printf '%s\n' "锁容器创建后没有处于运行状态" >&2
    return 3
  fi
  printf '%s\n' "$id"
}

# status from start_lock_container: 0 held, 1 busy, other is fatal.
take_lock_container(){
  local name="$1" status=0
  LOCK_TAKE_ID=
  LOCK_TAKE_ID=$(start_lock_container "$name") || status=$?
  if [ "$status" -eq 0 ]; then
    return 0
  fi
  if [ "$status" -eq 1 ]; then
    return 1
  fi
  if [ "$status" -eq 2 ]; then
    die "无法准备更新锁的 PostgreSQL 镜像，已停止。确认 Compose 配置里的 postgres 镜像已在本机或可以拉取。"
  fi
  if [ "$status" -eq 3 ] || [ "$status" -eq 5 ]; then
    die "更新锁容器无法启动，已停止。这不是其他更新正在占用锁。"
  fi
  die "锁容器没有保持运行，已停止。更新锁必须是正在运行的容器，否则 prune 会把它删掉。"
}

# A deployment child keeps the lock after its shell is killed. The shell
# records that PID before waiting, in the directory stored on the lock.
deployment_child_alive(){
  local piddir=$1 child
  [ -n "$piddir" ] && [ -f "$piddir/children" ] || return 1
  while IFS= read -r child || [ -n "$child" ]; do
    case "$child" in
      ""|*[!0-9]*) continue ;;
    esac
    if [ -d /proc ]; then
      if [ -d "/proc/$child" ]; then
        return 0
      fi
    elif ps -p "$child" >/dev/null 2>&1; then
      return 0
    fi
  done < "$piddir/children"
  return 1
}

# 0: this process, or a deployment child it started, is still the owner.
# 1: same host, namespace, and UID, and the PID is gone or reused.
# 2: same host and namespace, but no start time can be compared.
# 3: different host or PID namespace.
# 4: /proc hides another UID, so a missing PID is not proof of death.
owner_state(){
  local pid="$1" start="$2" host="$3" pidns="$4" uid="$5" piddir="${6:-}"
  local current our_host our_ns our_uid
  our_host=$(lock_host)
  our_ns=$(lock_pidns)
  our_uid=$(id -u)
  if [ -z "$our_host" ] || [ -z "$our_ns" ] || [ -z "$host" ] || [ -z "$pidns" ] \
    || [ "$host" != "$our_host" ] || [ "$pidns" != "$our_ns" ]; then
    return 3
  fi
  if [ -z "$pid" ]; then
    deployment_child_alive "$piddir" && return 0
    return 1
  fi
  if [ -d /proc ]; then
    if [ ! -d "/proc/$pid" ]; then
      # hidepid=2 hides another user's live process. Our own PID stays visible.
      if [ -z "$uid" ] || [ "$uid" != "$our_uid" ]; then
        return 4
      fi
      deployment_child_alive "$piddir" && return 0
      return 1
    fi
  elif ! ps -p "$pid" >/dev/null 2>&1; then
    deployment_child_alive "$piddir" && return 0
    return 1
  fi
  current=$(proc_starttime "$pid" || true)
  if [ -n "$start" ] && [ -n "$current" ]; then
    if [ "$start" = "$current" ]; then
      return 0
    fi
    deployment_child_alive "$piddir" && return 0
    return 1
  fi
  return 2
}

# 0 when the wall clock cannot bound the wait, or the two-hour bound has passed.
lock_wait_expired(){
  local wall=$1 now
  case "$wall" in
    ""|*[!0-9]*) return 0 ;;
  esac
  now=$(date +%s)
  [ $((now - wall)) -ge 7200 ]
}

lock_record(){
  # '|' is not IFS whitespace, so an empty label stays an empty field.
  docker container inspect -f '{{.Id}}|{{index .Config.Labels "artex.lock/pid"}}|{{index .Config.Labels "artex.lock/start"}}|{{index .Config.Labels "artex.lock/wall"}}|{{index .Config.Labels "artex.lock/host"}}|{{index .Config.Labels "artex.lock/pidns"}}|{{index .Config.Labels "artex.lock/uid"}}|{{index .Config.Labels "artex.lock/piddir"}}' "$1" 2>/dev/null || true
}

read_lock(){
  local record="$1"
  LOCK_ID= LOCK_PID= LOCK_START= LOCK_WALL= LOCK_HOST= LOCK_PIDNS= LOCK_UID= LOCK_PIDDIR=
  [ -n "$record" ] || return 1
  IFS='|' read -r LOCK_ID LOCK_PID LOCK_START LOCK_WALL LOCK_HOST LOCK_PIDNS LOCK_UID LOCK_PIDDIR <<EOF
$record
EOF
}

# 0: keep waiting. 1: same namespace and the owner is gone. 2: stop, the
# unreadable owner has passed the bound. 3: stop, another host or namespace.
# 4: stop, another UID is not visible in /proc.
owner_holds_lock(){
  local pid="$1" start="$2" wall="$3" host="$4" pidns="$5" uid="$6" piddir="${7:-}" state
  state=0
  owner_state "$pid" "$start" "$host" "$pidns" "$uid" "$piddir" || state=$?
  if [ "$state" -eq 0 ]; then
    return 0
  fi
  if [ "$state" -eq 1 ]; then
    return 1
  fi
  if [ "$state" -eq 3 ]; then
    return 3
  fi
  if [ "$state" -eq 4 ]; then
    return 4
  fi
  if lock_wait_expired "$wall"; then
    return 2
  fi
  return 0
}

# Remove only the container ID whose labels still name this dead owner.
reap_if_unchanged(){
  local name="$1" want_id="$2" want_pid="$3" want_start="$4" state
  read_lock "$(lock_record "$name")" || return 0
  [ "$LOCK_ID" = "$want_id" ] || return 0
  [ "$LOCK_PID" = "$want_pid" ] && [ "$LOCK_START" = "$want_start" ] || return 0
  state=0
  owner_state "$LOCK_PID" "$LOCK_START" "$LOCK_HOST" "$LOCK_PIDNS" "$LOCK_UID" "$LOCK_PIDDIR" || state=$?
  if [ "$state" -eq 1 ]; then
    docker rm -f "$LOCK_ID" >/dev/null 2>&1 || true
    return 0
  fi
  if [ "$state" -eq 3 ]; then
    die "更新锁由另一台主机或另一个 PID namespace 持有，无法按 PID 判断它是否已结束，已停止。确认没有更新在运行后删除容器：$name"
  fi
  if [ "$state" -eq 4 ]; then
    die "更新锁由其他用户持有，当前 /proc 看不到该进程，无法确认它是否仍在运行，已停止。确认没有更新在运行后删除容器：$name"
  fi
  if [ "$state" -eq 2 ] && lock_wait_expired "$LOCK_WALL"; then
    die "更新锁读不到持有者的启动时间，两小时上限已到，已停止。确认没有更新在运行后删除容器：$name"
  fi
}

reap_stale_update_lock(){
  local net="$1" dead_id="$2" dead_pid="$3" dead_start="$4" reap="${1}reap"
  local rpid rstart waited state
  if ! take_lock_container "$reap"; then
    read_lock "$(lock_record "$reap")" || true
    rpid=$LOCK_PID
    rstart=$LOCK_START
    if [ -z "$rpid" ]; then
      waited=${UPDATE_LOCK_REAPER_WAIT:-0}
      waited=$((waited + 1))
      UPDATE_LOCK_REAPER_WAIT=$waited
      if [ "$waited" -ge 5 ]; then
        die "更新锁的回收记录没有进程号，已停止。确认没有更新在运行后删除容器：$reap"
      fi
      sleep 1
      return 0
    fi
    UPDATE_LOCK_REAPER_WAIT=0
    state=0
    owner_state "$rpid" "$rstart" "$LOCK_HOST" "$LOCK_PIDNS" "$LOCK_UID" "$LOCK_PIDDIR" || state=$?
    if [ "$state" -eq 0 ]; then
      sleep 1
      return 0
    fi
    if [ "$state" -eq 3 ]; then
      die "更新锁的回收记录属于另一台主机或另一个 PID namespace，无法按 PID 判断它是否已结束，已停止。确认没有更新在运行后删除容器：$reap"
    fi
    if [ "$state" -eq 4 ]; then
      die "更新锁的回收记录由其他用户持有，当前 /proc 看不到该进程，无法确认它是否仍在运行，已停止。确认没有更新在运行后删除容器：$reap"
    fi
    if [ "$state" -eq 2 ]; then
      if lock_wait_expired "$LOCK_WALL"; then
        die "更新锁的回收记录读不到启动时间，两小时上限已到，已停止。确认没有更新在运行后删除容器：$reap"
      fi
      sleep 1
      return 0
    fi
    reap_if_unchanged "$reap" "$LOCK_ID" "$rpid" "$rstart"
    return 0
  fi
  UPDATE_LOCK_REAPER_WAIT=0
  UPDATE_LOCK_REAPER_ID=$LOCK_TAKE_ID
  reap_if_unchanged "$net" "$dead_id" "$dead_pid" "$dead_start"
  docker rm -f "$UPDATE_LOCK_REAPER_ID" >/dev/null 2>&1 || true
  UPDATE_LOCK_REAPER_ID=
}

# One name on every daemon. Container names are already scoped to the
# daemon that receives the API call, including daemons whose ID contains
# colons. Encoding the ID into the name rejects those daemons.
UPDATE_LOCK_NAME=artex-ymh-update-lock
COMPOSE_PIN_DIR=
COMPOSE_RESOLVED=

# Read one assignment from the project .env without shell expansion.
# Compose itself loads COMPOSE_FILE from that file when the shell has not
# exported it.
dotenv_value(){
  local key=$1
  [ -f .env ] || return 0
  python3 - "$key" .env <<'PY'
import sys
key, path = sys.argv[1], sys.argv[2]
for raw in open(path):
    line = raw.strip()
    if not line or line.startswith("#"):
        continue
    if line.startswith("export "):
        line = line[len("export "):].lstrip()
    if "=" not in line:
        continue
    name, value = line.split("=", 1)
    if name.strip() != key:
        continue
    value = value.strip()
    if len(value) >= 2 and value[0] == value[-1] and value[0] in "'\"":
        value = value[1:-1]
    sys.stdout.write(value)
    break
PY
}

# The file list Compose would use before any temporary image override.
# An exported COMPOSE_FILE wins. Otherwise the value in .env wins.
# Otherwise the default file plus an automatically discovered override.
effective_compose_files(){
  local sep main override candidate listed
  if [ -n "${COMPOSE_FILE:-}" ]; then
    printf '%s\n' "$COMPOSE_FILE"
    return 0
  fi
  listed=$(dotenv_value COMPOSE_FILE || true)
  if [ -n "$listed" ]; then
    printf '%s\n' "$listed"
    return 0
  fi
  sep=${COMPOSE_PATH_SEPARATOR:-}
  if [ -z "$sep" ]; then
    sep=$(dotenv_value COMPOSE_PATH_SEPARATOR || true)
  fi
  [ -n "$sep" ] || sep=:
  main=
  for candidate in compose.yaml compose.yml docker-compose.yaml docker-compose.yml; do
    if [ -f "$candidate" ]; then
      main=$PWD/$candidate
      break
    fi
  done
  if [ -z "$main" ]; then
    main=$PWD/docker-compose.yml
  fi
  override=
  for candidate in compose.override.yaml compose.override.yml docker-compose.override.yaml docker-compose.override.yml; do
    if [ -f "$candidate" ]; then
      override=$PWD/$candidate
      break
    fi
  done
  if [ -n "$override" ]; then
    printf '%s%s%s\n' "$main" "$sep" "$override"
  else
    printf '%s\n' "$main"
  fi
}

ensure_pin_dir(){
  if [ -n "${COMPOSE_PIN_DIR:-}" ] && [ -d "$COMPOSE_PIN_DIR" ]; then
    return 0
  fi
  COMPOSE_PIN_DIR=$(mktemp -d "${TMPDIR:-/tmp}/artex-compose.XXXXXX") || die "无法创建 Compose 覆盖目录，已停止"
}

# Write the project Compose has already resolved, then pin images on top
# of that file. Reconstructing the file list from the shell and .env drops
# a volume override that was selected only through COMPOSE_ENV_FILES.
capture_resolved_compose(){
  local snapshot
  if [ -n "${COMPOSE_RESOLVED:-}" ] && [ -f "$COMPOSE_RESOLVED" ]; then
    return 0
  fi
  ensure_pin_dir
  snapshot=$COMPOSE_PIN_DIR/resolved.yml
  docker compose config -o "$snapshot" || die "无法读取有效的 Compose 配置，已停止"
  [ -s "$snapshot" ] || die "无法读取有效的 Compose 配置，已停止"
  COMPOSE_RESOLVED=$snapshot
  COMPOSE_FILE=$snapshot
  export COMPOSE_FILE COMPOSE_RESOLVED
}

# Run a deployment command as a child this lock still owns if the shell is
# killed. The PID is recorded before wait, in the directory named by the
# lock, so a later updater sees the child after this shell is gone.
run_locked(){
  local child
  "$@" &
  child=$!
  if [ -n "${COMPOSE_PIN_DIR:-}" ]; then
    printf '%s\n' "$child" >> "$COMPOSE_PIN_DIR/children"
  fi
  wait "$child"
}

append_compose_override(){
  local pin=$1 sep base
  if [ -z "${COMPOSE_PATH_SEPARATOR:-}" ]; then
    sep=$(dotenv_value COMPOSE_PATH_SEPARATOR || true)
    if [ -n "$sep" ]; then
      COMPOSE_PATH_SEPARATOR=$sep
      export COMPOSE_PATH_SEPARATOR
    fi
  fi
  sep=${COMPOSE_PATH_SEPARATOR:-:}
  base=$(effective_compose_files) || die "无法确定 Compose 文件清单，已停止"
  COMPOSE_FILE="${base}${sep}${pin}"
  export COMPOSE_FILE
}

# Build and deploy artex under a tag that belongs to this invocation.
# A shell killed with SIGKILL does not run the lock trap, and its compose
# build can still finish. That build must not retag the image this
# invocation is about to start. After a successful start, publish the
# same image as artex-ymh:local so later recovery commands select it.
pin_artex_image(){
  local nonce tag pin
  nonce=$(date +%s)-$$
  tag=artex-ymh:build-$nonce
  capture_resolved_compose
  ensure_pin_dir
  pin=$COMPOSE_PIN_DIR/artex.yml
  cat > "$pin" <<EOF
services:
  artex:
    image: $tag
    pull_policy: never
EOF
  append_compose_override "$pin"
  export ARTEX_BUILD_IMAGE=$tag
}

# Pin postgres to the image ID currently selected, before preflight and
# before startup, so a retag of that name cannot change the database.
pin_built_postgres_image(){
  local name id pin
  name=$(configured_postgres_image) || die "无法读取 Compose 里的 PostgreSQL 镜像，已停止"
  id=$(docker image inspect "$name" --format '{{.Id}}') || die "无法读取 PostgreSQL 镜像 ID，已停止：$name"
  id=$(printf '%s' "$id" | tr -d '[:space:]')
  [ -n "$id" ] || die "无法读取 PostgreSQL 镜像 ID，已停止：$name"
  ensure_pin_dir
  pin=$COMPOSE_PIN_DIR/postgres.yml
  cat > "$pin" <<EOF
services:
  postgres:
    image: $id
    pull_policy: never
EOF
  append_compose_override "$pin"
}

# Image-only services (Traefik and similar) are not built and are not the
# pinned PostgreSQL or ARTEX images. Fetch them before PostgreSQL starts.
pull_unbuilt_images(){
  local names
  names=$(docker compose config --format json | python3 -c '
import json, sys
doc = json.load(sys.stdin)
for name, svc in (doc.get("services") or {}).items():
    if not isinstance(svc, dict):
        continue
    if name in ("postgres", "artex"):
        continue
    if svc.get("build"):
        continue
    image = svc.get("image") or ""
    if not isinstance(image, str) or not image or image.startswith("artex-ymh:"):
        continue
    print(name)
') || die "无法读取 Compose 服务清单，已停止"
  if [ -z "$names" ]; then
    return 0
  fi
  set --
  while IFS= read -r svc; do
    [ -n "$svc" ] || continue
    set -- "$@" "$svc"
  done <<EOF
$names
EOF
  docker compose pull "$@"
}

publish_deployed_artex(){
  [ -n "${ARTEX_BUILD_IMAGE:-}" ] || die "没有本次构建的 ARTEX 镜像，已停止"
  docker tag "$ARTEX_BUILD_IMAGE" artex-ymh:local
}

acquire_update_lock(){
  local net
  local seen_id seen_pid seen_start announced empty_wait state
  command -v docker >/dev/null 2>&1 || die "未检测到 docker，无法锁定 artex-ymh:local"
  docker info --format '{{.ID}}' >/dev/null || die "无法读取 Docker daemon ID，已停止更新"
  net=$UPDATE_LOCK_NAME
  if [ -z "$(lock_host)" ] || [ -z "$(lock_pidns)" ]; then
    die "无法确认本机或 PID namespace，已停止更新"
  fi
  announced=0
  empty_wait=0
  trap release_update_lock EXIT
  trap 'exit 130' INT
  trap 'exit 143' TERM
  # The lock label records this path, so it has to exist before create.
  ensure_pin_dir
  while true; do
    if take_lock_container "$net"; then
      UPDATE_LOCK_ID=$LOCK_TAKE_ID
      break
    fi
    read_lock "$(lock_record "$net")" || true
    if [ -z "$LOCK_PID" ]; then
      empty_wait=$((empty_wait + 1))
      if [ "$empty_wait" -ge 5 ]; then
        die "更新锁没有进程号，已停止。确认没有更新在运行后删除容器：$net"
      fi
      sleep 1
      continue
    fi
    empty_wait=0
    state=0
    owner_holds_lock "$LOCK_PID" "$LOCK_START" "$LOCK_WALL" "$LOCK_HOST" "$LOCK_PIDNS" "$LOCK_UID" "$LOCK_PIDDIR" || state=$?
    if [ "$state" -eq 0 ]; then
      if [ "$announced" -eq 0 ]; then
        info "另一个更新正在构建或部署，等待它结束后继续…"
        announced=1
      fi
      sleep 1
      continue
    fi
    if [ "$state" -eq 2 ]; then
      die "更新锁读不到持有者的启动时间，两小时上限已到，已停止。确认没有更新在运行后删除容器：$net"
    fi
    if [ "$state" -eq 3 ]; then
      die "更新锁由另一台主机或另一个 PID namespace 持有，无法按 PID 判断它是否已结束，已停止。确认没有更新在运行后删除容器：$net"
    fi
    if [ "$state" -eq 4 ]; then
      die "更新锁由其他用户持有，当前 /proc 看不到该进程，无法确认它是否仍在运行，已停止。确认没有更新在运行后删除容器：$net"
    fi
    seen_id=$LOCK_ID
    seen_pid=$LOCK_PID
    seen_start=$LOCK_START
    reap_stale_update_lock "$net" "$seen_id" "$seen_pid" "$seen_start"
  done
}
