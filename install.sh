#!/usr/bin/env bash
# 在现有 Compose 站点旁安装视频扩展。所有管理操作均限定到选定的容器和数据库。
set +x
set -Eeuo pipefail
umask 077
cd "$(dirname "$0")"
project=$(pwd -P)
root="$project/config/bridge-state"
action=${1:-help}
if [[ $# -gt 0 ]]; then shift; fi
usage() {
    cat <<'HELP'
在项目根目录运行
  ./install.sh install --url https://api.example.com/video
  ./install.sh check
  ./install.sh upgrade [--image 已构建的本地镜像]
  ./install.sh remove
首次安装可指定 --app 原站容器 --pg 数据库容器 --network 网络名 --port 18090
原站通过安装向导配置数据库时，可指定 --db-host 容器内主机名 --db-name 库名。
共享网络为 internal 时，另加 --egress-network 原站的外联网络名。
独立域名部署时另加 --parent-origin https://原站域名。
指定 --image 时只使用本地已有镜像，省略时从当前目录构建。
--path-checked 表示站长已核实路径未被占用。--yes 跳过执行确认，不跳过其他检查。
--preview 只读检查目标和原站能力，不构建、不创建数据库对象、不启动或停止服务。
HELP
}
die() { echo "未执行或未完成：$*" >&2; exit 1; }
case "$action" in
    help|--help|-h) usage; exit 0 ;;
    install|check|upgrade|remove) ;;
    *) usage; exit 2 ;;
esac
app= pg= net= url= image= parent_origin= port= host_hint= name_hint= egress= yes=0 path_checked=0 preview=0
while [[ $# -gt 0 ]]; do
    case "$1" in
        --url|--app|--pg|--network|--port|--image|--parent-origin|--db-host|--db-name|--egress-network)
            [[ $# -ge 2 && -n "$2" && "$2" != -* ]] || die "$1 缺少参数"
            case "$1" in
                --db-host) host_hint=$2 ;; --db-name) name_hint=$2 ;; --egress-network) egress=$2 ;;
                --parent-origin) parent_origin=${2%/} ;; --url) url=${2%/} ;; --app) app=$2 ;; --pg) pg=$2 ;;
                --network) net=$2 ;; --port) port=$2 ;; --image) image=$2 ;;
            esac
            shift 2 ;;
        --yes) yes=1; shift ;;
        --path-checked) path_checked=1; shift ;;
        --preview) preview=1; shift ;;
        *) die "不支持的参数 $1" ;;
    esac
done

for cmd in docker openssl curl sed awk grep; do
    command -v "$cmd" >/dev/null || die "缺少 $cmd"
done
docker info >/dev/null 2>&1 || die '无法访问本机 Docker'
[[ "${DOCKER_HOST:-unix:}" == unix:* ]] || die '仅支持本机 Docker socket'
[[ "$(docker context inspect --format '{{.Endpoints.docker.Host}}')" == unix:* ]] || die '请切换到 Docker 本地上下文'
[[ ! -L config && ! -L "$root" && ! -L "$root/site" && ! -L "$root/nginx.conf" && ! -L "$root/bridge.json" ]] || die '配置目录不能是软链接'
name_ok() { [[ "$1" =~ ^[a-zA-Z0-9][a-zA-Z0-9_.-]*$ ]]; }
port_ok() { [[ "$1" =~ ^[1-9][0-9]{0,4}$ ]] && (( $1 <= 65535 )); }
running() { [[ "$(docker inspect --type container -f '{{.State.Running}}' "$1" 2>/dev/null)" == true ]]; }
networks() { docker inspect --type container -f '{{range $n,$v := .NetworkSettings.Networks}}{{println $n}}{{end}}' "$1" | sed '/^$/d'; }
# 禁止输出容器环境。仅读取原站的非敏感连接元数据，不复制原站密码。
site_field() {
    docker inspect --type container -f "{{range .Config.Env}}{{if eq (index (split . \"=\") 0) \"$1\"}}{{println .}}{{end}}{{end}}" "$app" |
        sed -n "s/^$1=//p"
}
# 避免多站点自动选错库。候选显示容器名，不枚举环境或数据库内容。
select_target() {
    local label=$1 options=$2 choice
    [[ -n "$options" ]] || die "没有找到 $label，请显式指定"
    if [[ "$options" != *$'\n'* ]]; then printf '%s' "$options"; return; fi
    printf '找到多个%s，请输入完整名称\n%s\n' "$label" "$options" >&2
    [[ -t 0 && "$yes" == 0 ]] || die "请用命令行显式指定 $label"
    read -r choice
    grep -Fxq -- "$choice" <<< "$options" || die "选择无效"
    printf '%s' "$choice"
}
existing=0
if [[ -f "$root/site" ]]; then
    [[ -z "$app$pg$net$url$port$parent_origin$host_hint$name_hint$egress" ]] || die '已有持久配置，不允许更改安装目标。重复安装请只运行 ./install.sh install'
    existing=1
    { read -r app; read -r pg; read -r net; read -r url; read -r port; read -r tag; read -r db_orig; read -r api_port_orig; read -r parent_origin; read -r host_hint; read -r egress; } < "$root/site"
    name_hint=$db_orig
    [[ "$tag" =~ ^[0-9a-f]{16}$ && -s "$root/bridge.json" ]] || die '本地状态不完整，需从备份恢复'
else
    [[ "$action" == install ]] || die '找不到当前安装，需在原项目目录执行'
    [[ ! -e "$root" ]] || die '已有未识别的配置目录，不会覆盖'
    if [[ -z "$app" ]]; then
        app=$(select_target 'Sub2API 容器 (--app)' "$(docker ps --format '{{.Names}} {{.Image}} {{.Label "com.docker.compose.service"}}' | awk '$3=="sub2api" || $2~/^(.*\/)?weishaw\/sub2api([:@]|$)/ {print $1}')")
    fi
    if [[ -z "$url" && -t 0 && "$yes" == 0 ]]; then
        read -r -p '公开地址，例如 https://api.example.com/video  ' url
        url=${url%/}
    fi
    port=${port:-18090}
    tag=$(openssl rand -hex 8)
fi
name_ok "$app" && running "$app" || die '原站容器无效或不在运行'
[[ "$url" =~ ^https://[a-zA-Z0-9][a-zA-Z0-9.-]*(:[1-9][0-9]{0,4})?(/video)?$ ]] || die '公开地址须为 HTTPS 域名或其 /video 路径'
prefix=
if [[ "$url" == */video ]]; then prefix=/video; fi
if [[ -n "$parent_origin" ]]; then
    [[ "$parent_origin" =~ ^https://[a-zA-Z0-9][a-zA-Z0-9.-]*(:[1-9][0-9]{0,4})?$ ]] || die '原站地址应为无路径的 HTTPS 来源'
elif [[ -z "$prefix" ]]; then
    die '独立域名需指定 --parent-origin https://原站域名'
fi
port_ok "$port" && (( port >= 1024 )) || die '外挂端口需在 1024 到 65535 之间'
# 版本仅作提示。二开镜像可能没有标准版本输出，是否能部署由下方的能力检查决定。
version=$(docker exec "$app" /app/sub2api -version 2>&1 |
    sed -nE 's/.*Sub2API v?([0-9]+\.[0-9]+\.[0-9]+[[:alnum:].+-]*).*/\1/p' | sed -n '1p') || version=
version=${version:+v$version}
version=${version:-未知}
if [[ "$version" != v0.2.32 && "$action" != remove ]]; then
    echo "提示：原站版本 $version 未做完整扣退验证，将按实际能力检查。请在测试站核对登录、扣款和退款。" >&2
fi
db_host=$(site_field DATABASE_HOST)
db=$(site_field DATABASE_DBNAME)
if [[ -z "$db" || -z "$db_host" ]]; then
    echo '提示：数据库信息未全部出现在原站容器配置中。请确保指定的主机、数据库和原站实际使用的一致，脚本不会读取原站配置文件。'
fi
[[ -z "$host_hint" || -z "$db_host" || "$db_host" == "$host_hint" ]] || die '数据库主机与原站配置冲突'
[[ -z "$name_hint" || -z "$db" || "$db" == "$name_hint" ]] || die '库名与原站配置冲突'
db_host=${db_host:-$host_hint}
db=${db:-$name_hint}
api_port=$(site_field SERVER_PORT); api_port=${api_port:-8080}
db_port=$(site_field DATABASE_PORT); db_port=${db_port:-5432}
name_ok "$db_host" && name_ok "$db" && port_ok "$api_port" && [[ "$db_port" == 5432 ]] || die '仅支持明确配置 PostgreSQL 地址、库名及默认数据库端口的 Docker 站点'
if ((existing)); then
    [[ "$db" == "$db_orig" && "$api_port" == "$api_port_orig" ]] || die '原站数据库或端口发生变化，需人工确认'
fi
if [[ -z "$pg" ]]; then
    compose_project=$(docker inspect --type container -f '{{index .Config.Labels "com.docker.compose.project"}}' "$app")
    name_ok "$compose_project" || die '无法判断 Compose 项目，请指定 --pg'
    pg=$(select_target 'PostgreSQL 容器 (--pg)' "$(docker ps --filter "label=com.docker.compose.project=$compose_project" --filter label=com.docker.compose.service=postgres --format '{{.Names}}')")
fi
name_ok "$pg" && running "$pg" || die 'PostgreSQL 容器无效或不在运行'
common=$(networks "$app" | while read -r n; do
    if [[ "$n" != bridge && "$n" != host && "$n" != none ]] && networks "$pg" | grep -Fxq -- "$n"; then echo "$n"; fi
done)
[[ -n "$net" ]] || net=$(select_target '共享网络 (--network)' "$common")
name_ok "$net" && grep -Fxq -- "$net" <<< "$common" || die '两个容器不在指定的用户网络'
if [[ $(docker network inspect -f '{{.Internal}}' "$net") == true ]]; then
    name_ok "$egress" && networks "$app" | grep -Fxq -- "$egress" && [[ $(docker network inspect -f '{{.Internal}}' "$egress") == false ]] ||
        die '共享网络无外网出口，需通过 --egress-network 指定原站另一个能出网的用户网络'
    [[ "$egress" != bridge && "$egress" != host && "$egress" != none ]] || die '请指定可共享的自定义网络'
elif [[ -n "$egress" ]]; then
    die '共享网络已有外网出口，无需 --egress-network'
fi
# 原站配置的主机名须对应目标数据库本身。运行时使用确定的容器名以避免 DNS 别名重叠。
aliases=$(docker inspect --type container -f "{{range (index .NetworkSettings.Networks \"$net\").Aliases}}{{println .}}{{end}}" "$pg")
[[ "$pg" == "$db_host" ]] || grep -Fxq -- "$db_host" <<< "$aliases" || die '原站数据库主机与选定容器不匹配'
runtime="vb_run_$tag"
migrator="vb_mig_$tag"
marker="sub2api-video-bridge-$tag"
container="video-bridge-$tag"
# 管理 SQL 只走目标 PostgreSQL 容器内的本地套接字。关闭启动脚本，出错或未授权时停止。
sql() {
    docker exec -i "$pg" sh -ec 'exec psql -X -w -qAt -v ON_ERROR_STOP=1 -U "${POSTGRES_USER:-postgres}" "$@"' sh \
        -d "$db" -v "runtime=$runtime" -v "migrator=$migrator" -v "marker=$marker" "$@"
}
valid=$(sql -c "SELECT rolsuper AND current_setting('server_version_num')::int >= 140000 FROM pg_roles WHERE rolname=current_user") ||
    die '无法通过容器本地管理员访问原站数据库'
[[ "$valid" == t ]] || die '需 PostgreSQL 14+ 和容器本地数据库超级用户权限'

# 卸载只依赖原有安装归属、权限、排空和备份，不要求原站仍有接单能力。
if [[ "$action" != remove ]]; then
    missing=$(sql < deploy/compatibility.sql) || die '无法核实原站数据库结构'
    [[ -z "$missing" ]] || die "原站缺少必要能力或数据库迁移未完成：$missing"
    # 只从原站容器内请求公开设置，不发送凭据，也不输出站点配置。
    command -v jq >/dev/null 2>&1 || die '请在宿主机安装 jq 以检查原站菜单配置'
    docker exec "$app" curl -q -fsS --noproxy '*' --max-time 8 "http://127.0.0.1:$api_port/api/v1/settings/public" |
        jq -se 'length == 1 and (.[0] | .code == 0 and (.data.custom_menu_items | type == "array"))' >/dev/null 2>&1 ||
        die '无法确认自定义菜单支持。请检查原站容器内的 curl、服务端口和 /api/v1/settings/public 的 custom_menu_items'
    echo '原站基础能力检查通过。首次接单前请验证专用管理密钥的余额读写权限和实际扣退。'
fi
schema_marker=$(sql -c "SELECT coalesce(obj_description(oid,'pg_namespace'),'-') FROM pg_namespace WHERE nspname='video_bridge'")
if [[ -n "$schema_marker" ]]; then
    [[ "$existing" == 1 && "$schema_marker" == "$marker" ]] || die '存在其他 video_bridge Schema，拒绝复用'
    [[ $(sql < deploy/check.sql) == t ]] || die '运行账号或原站只读权限不符合要求'
elif ((existing)); then
    die '原站已没有对应 Schema，不会重建或覆盖现有状态'
fi

exists() { docker inspect --type container "$container" >/dev/null 2>&1; }
if exists; then
    [[ "$existing" == 1 && $(docker inspect --type container -f '{{index .Config.Labels "video-bridge.installation"}}' "$container") == "$marker" ]] || die '容器名称已被占用'
fi
health() {
    running "$container" && curl -fsS --noproxy '*' --max-time 3 "http://127.0.0.1:$port$prefix/healthz" >/dev/null 2>&1
}
details() {
    printf '原站 %s %s，网络 %s，数据库 %s/%s\n' "$app" "$version" "$net" "$pg" "$db"
    if [[ -n "$egress" ]]; then echo "出站网络 $egress"; fi
    printf '独立角色 %s、%s，Schema video_bridge，视图 site_users\n' "$runtime" "$migrator"
    printf '外挂容器 %s，监听 127.0.0.1:%s，地址 %s\n' "$container" "$port" "$url"
}
menus() {
    printf '反向代理片段见 config/bridge-state/nginx.conf，请在应用前检查站点路径和日志策略。\n'
    printf '视频中心（用户） %s/dashboard\n视频管理（管理员） %s/admin\n' "$url" "$url"
}
details
if [[ "$action" == check ]] || { [[ "$action" == install ]] && exists; }; then
    health || die '服务未就绪，请先检查容器并在必要时执行 upgrade'
    menus
    echo '检查通过，原有配置保持不变。'
    exit 0
fi
if [[ "$action" == install ]]; then
    if docker ps --format '{{.Ports}}' | grep -Eq ":$port->" || ( : >/dev/tcp/127.0.0.1/"$port" ) 2>/dev/null; then
        die '本地端口已占用'
    fi
    if [[ "$existing" == 0 && "$path_checked" == 0 && "$preview" == 0 ]]; then
        [[ -t 0 && "$yes" == 0 ]] || die '请核实外部反向代理的目标路径未被占用后追加 --path-checked'
        read -r -p "确认代理中的 $url/ 路径空闲，独立域名使用独立 server？[yes/N] " answer
        [[ "$answer" == yes ]] || die '已取消'
    fi
fi
if [[ "$action" == remove || "$action" == upgrade ]]; then
    echo '先停止接单并检查未结订单。有待结订单时原服务继续运行。保留配置、账本和备份。'
fi
[[ "$action" == remove ]] || echo "将使用 ${image:-本地源码构建的镜像} 迁移并启动视频扩展。"
if ((preview)); then echo '只读预检结束。'; exit 0; fi
if [[ "$yes" == 0 ]]; then
    [[ -t 0 ]] || die '无交互终端。确认上面的操作后可追加 --yes'
    read -r -p "执行 $action？[yes/N] " answer
    [[ "$answer" == yes ]] || die '已取消'
fi
mkdir -p "$project/config"
lock="$project/config/.bridge-install-lock"
mkdir "$lock" 2>/dev/null || die '安装操作正在运行或上次异常退出，请先检查锁目录'
migration_open=0
stage=
cleanup() {
    if ((migration_open)); then
        # 角色的登录窗口另有数据库端到期时间，防止主机意外退出后长期可用。
        sql -c "ALTER ROLE $migrator NOLOGIN PASSWORD NULL" >/dev/null || echo '请立即核查迁移角色并禁用其登录' >&2
    fi
    if [[ -n "$stage" ]]; then rm -rf -- "$stage"; fi
    rmdir "$lock"
}
trap cleanup EXIT
trap 'exit 1' HUP INT TERM
stage=$(mktemp -d "$project/config/.vb.XXXXXX")
if [[ "$action" != remove ]]; then
    if [[ -z "$image" ]]; then
        grep -Eq '^config/?$' .dockerignore || die '.dockerignore 须排除 config/ 目录'
        image="sub2api-video-bridge:$tag"
        docker build --tag "$image" .
    fi
    image=$(docker image inspect --format '{{.Id}}' "$image") || die '请检查镜像是否已在本地'
fi
if [[ "$action" == upgrade || "$action" == remove ]]; then
    if exists; then
        running "$container" || die '原外挂已停止，请检查并启动后执行排空检查'
        docker exec "$container" /bridge -config /app/config/bridge.json -drain || die '尚未排空或检查失败，保留容器。请在后台核账后重试'
        docker stop --time 150 "$container" >/dev/null
        # 排空检查与停止进程之间仍可能有人重新打开接单。停机后再检查一次，失败则恢复服务。
        if [[ "$(sql -c "SELECT NOT enabled AND NOT EXISTS(SELECT FROM video_bridge.orders WHERE due IS NOT NULL OR payment IN ('debit_review','refund_review')) FROM video_bridge.settings WHERE singleton")" != t ]]; then
            docker start "$container" >/dev/null
            die '停机前接单状态发生变化或出现未结订单，已恢复原容器，请核实后重试'
        fi
    elif [[ "$action" == remove ]]; then
        echo '未找到运行容器，配置和数据保持不变。'
        exit 0
    fi
    # 先停止写入再备份。备份失败时绝不删除旧容器或迁移表结构。
    backup="$root/backup-$(date -u +%Y%m%dT%H%M%SZ)-$(openssl rand -hex 3).dump"
    if ! docker exec "$pg" sh -ec 'exec pg_dump -w -Fc -U "${POSTGRES_USER:-postgres}" -d "$1" -n video_bridge' sh "$db" > "$stage/db.dump"; then
        if exists; then docker start "$container" >/dev/null; fi
        die '备份失败，原表保持不变'
    fi
    if ! docker exec -i "$pg" pg_restore -l < "$stage/db.dump" >/dev/null; then
        if exists; then docker start "$container" >/dev/null; fi
        die '备份目录校验失败，原表保持不变'
    fi
    mv "$stage/db.dump" "$backup"
    if exists; then docker rm "$container" >/dev/null; fi
    if [[ "$action" == remove ]]; then
        echo '已卸载服务。请移除菜单和反代。数据库对象、主密钥与备份已保留。'
        exit 0
    fi
fi

# 凭据仅在受保护目录内生成，不放入环境变量、Docker 参数、镜像或日志。
write_config() {
    local target=$1 user=$2 pass=$3 key=$4
    printf '{"listen":":8090","database_url":"postgres://%s:%s@%s:5432/%s?sslmode=disable","sub2api_url":"http://%s:%s","public_url":"%s","parent_origin":"%s","master_key":"%s"}\n' \
        "$user" "$pass" "$pg" "$db" "$app" "$api_port" "$url" "$parent_origin" "$key" > "$target"
    # 父目录 0700，仅将单文件作为只读挂载供容器的非 root 账号读取。
    chmod 0444 "$target"
}
if ((!existing)); then
    run_pass=$(openssl rand -hex 32)
    mkdir "$stage/state"
    write_config "$stage/state/bridge.json" "$runtime" "$run_pass" "$(openssl rand -hex 32)"
    printf '%s\n' "$app" "$pg" "$net" "$url" "$port" "$tag" "$db" "$api_port" "$parent_origin" "$db_host" "$egress" >"$stage/state/site"
    [[ ! -e "$root" ]] || die '目标已存在'
    # 先保存本地恢复材料。通过 psql 的口令命令在客户端加密，不拼接明文 SQL。
    mv "$stage/state" "$root"
    if ! {
        cat deploy/bootstrap.sql
        printf 'SET LOCAL password_encryption = '\''scram-sha-256'\'';\n\\password %s\n%s\n%s\n' "$runtime" "$run_pass" "$run_pass"
        cat deploy/check.sql
        printf '%s\n' '\gset' '\if :safe' '\else' 'SELECT 1 / 0;' '\endif'
    } | sql -1 -f - >/dev/null 2>"$stage/bootstrap.err"; then
        if grep -q 'division by zero' "$stage/bootstrap.err"; then
            echo '当前权限不符合隔离要求。请检查 PUBLIC 继承的表访问与 public Schema 建表权限。' >&2
        fi
        if found=$(sql -c "SELECT 1 FROM pg_namespace WHERE nspname='video_bridge'") && [[ -z "$found" ]]; then
            mv "$root" "$stage/failed"
        fi
        die '初始化事务失败，请确认 PostgreSQL 版本、权限与对象冲突'
    fi
    unset run_pass
fi
[[ $(sql < deploy/check.sql) == t ]] || die '无法确认数据库权限隔离，拒绝启动'
sed -e "s|@PREFIX@|$prefix|g" -e "s|@PORT@|$port|g" deploy/nginx.conf.in > "$root/nginx.conf"
runtime_flags=(--network "$net" --user 10001:10001 --read-only --cap-drop ALL --security-opt no-new-privileges)
config_path=/app/config/bridge.json
mig_pass=$(openssl rand -hex 32)
write_config "$stage/migrate.json" "$migrator" "$mig_pass" "$(openssl rand -hex 32)"
migration_open=1
{
    printf 'SET LOCAL password_encryption = '\''scram-sha-256'\'';\n\\password %s\n%s\n%s\n' "$migrator" "$mig_pass" "$mig_pass"
    echo "SELECT format('ALTER ROLE %I LOGIN VALID UNTIL %L', :'migrator', now()+interval '10 minutes') \\gexec"
} | sql -1 -f - >/dev/null 2>"$stage/login.err" || die '启用临时迁移账号失败'
unset mig_pass
docker run --rm "${runtime_flags[@]}" -v "$stage/migrate.json:$config_path:ro" "$image" -config "$config_path" -migrate || die '迁移失败，保留数据和配置，修复后重跑 install'
sql -c "ALTER ROLE $migrator NOLOGIN PASSWORD NULL" >/dev/null
migration_open=0
[[ $(sql < deploy/check.sql) == t ]] || die '迁移后权限核验失败'
if [[ -n "$egress" ]]; then runtime_flags+=(--network "$egress"); fi
docker run -d "${runtime_flags[@]}" --name "$container" --label "video-bridge.installation=$marker" \
    --restart unless-stopped -p "127.0.0.1:$port:8090" -v "$root/bridge.json:$config_path:ro" "$image" -config "$config_path" >/dev/null
for ((i=0; i<30; i++)); do
    if health; then
        menus
        echo '启动成功。请先在视频管理核对价格与权限，确认管理员充值返佣已关闭。'
        exit 0
    fi
    sleep 1
done
die '健康检查未通过，保留容器和配置以便诊断'
