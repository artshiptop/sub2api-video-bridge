#!/usr/bin/env bash
# 本地集成测试。新建隔离网络、原站及临时数据库，不连接已有站点。
set +x
set -Eeuo pipefail
umask 077
cd "$(dirname "$0")/.."
work=$(mktemp -d)
id="vb-fixture-$(openssl rand -hex 6)"
app="$id-app"
pg="$id-pg"
redis="$id-redis"
upstream=weishaw/sub2api:0.2.32
port=$((20000+RANDOM))
cleanup() {
    if [[ -f "$work/config/bridge-state/site" ]]; then
        tag=$(sed -n '6p' "$work/config/bridge-state/site")
        if [[ "$tag" =~ ^[a-f0-9]{16}$ ]]; then docker rm -f "video-bridge-$tag" >/dev/null 2>&1 || true; fi
    fi
    docker rm -f "$pg" "$app" "$redis" >/dev/null 2>&1 || true
    docker network rm "$id" "$id-out" >/dev/null 2>&1 || true
    docker image rm "$id" >/dev/null 2>&1 || true
    rm -rf "$work"
}
trap cleanup EXIT
if [[ $# -ge 1 && "$1" != --* ]]; then
    image=$1
    shift
else
    docker build -q -t "$id" . >/dev/null
    image=$id
fi
cp install.sh "$work"
cp -r deploy "$work"
cd "$work"
alt=0
for opt in "$@"; do
    case "$opt" in
        --internal) alt=1 ;;
        --sub2api=*) upstream="weishaw/sub2api:${opt#*=}" ;;
        *) echo "未知选项 $opt" >&2; exit 2 ;;
    esac
done
if ((alt)); then
    docker network create --internal "$id" >/dev/null
    docker network create "$id-out" >/dev/null
else
    docker network create "$id" >/dev/null
fi
# 由原站自行迁移临时数据库。配置只存在于测试容器的内存文件系统中。
docker run --rm -d --name "$pg" --network "$id" --network-alias postgres --tmpfs /tmp --user postgres \
    --label "com.docker.compose.project=$id" --label com.docker.compose.service=postgres \
    --entrypoint /bin/sh postgres:18-alpine -ec 'umask 077; head -c 32 /dev/urandom|base64 >/tmp/pass; initdb -D /tmp/db --auth-local=trust --auth-host=scram-sha-256 --pwfile=/tmp/pass >/dev/null; echo "host all all samenet scram-sha-256" >> /tmp/db/pg_hba.conf; exec postgres -D /tmp/db -h "*"' >/dev/null
app_args=(--network "$id" --name "$app" --label "com.docker.compose.project=$id")
if ((alt)); then
    app_args+=(--network "$id-out")
else
    app_args+=(--env DATABASE_DBNAME=postgres --env DATABASE_HOST=postgres)
fi
docker run --rm -d --name "$redis" --network "$id" --network-alias redis redis:7-alpine >/dev/null
for ((i=0;i<40;i++)); do
    if docker exec "$pg" pg_isready -U postgres >/dev/null 2>&1; then break; fi
    sleep 1
done
query() { docker exec -i "$pg" psql -qAt -U postgres -v ON_ERROR_STOP=1 -c "$1"; }
docker run -d --rm "${app_args[@]}" --tmpfs /app/data --entrypoint /bin/sh "$upstream" -ec '
    until [ -f /app/data/.installed ]; do sleep 1; done
    exec /app/docker-entrypoint.sh /app/sub2api' >/dev/null
# 通过 stdin 传递本次测试使用的随机密码，避免经命令参数或日志暴露。
docker exec "$pg" cat /tmp/pass | docker exec -i "$app" sh -ec '
    umask 077
    read -r password
    cat > /app/data/config.yaml <<EOF
server: {host: 0.0.0.0, port: 8080, mode: release}
database: {host: postgres, port: 5432, user: postgres, password: "$password", dbname: postgres, sslmode: disable}
redis: {host: redis, port: 6379}
jwt: {secret: "$(head -c 36 /dev/urandom | base64)", expire_hour: 24}
timezone: UTC
EOF
    touch /app/data/.installed'
start=$(docker inspect -f '{{.State.StartedAt}}' "$app")
for ((i=0;i<90;i++)); do
    if docker exec "$app" curl -q -fsS --noproxy '*' --max-time 3 http://127.0.0.1:8080/api/v1/settings/public >/dev/null 2>&1; then break; fi
    sleep 1
done
[[ "$i" -lt 90 ]] || { echo '隔离原站未就绪' >&2; exit 1; }
query "INSERT INTO public.users(id,role,status,balance,email,password_hash) VALUES (1,'user','active',10,'test@example.invalid','test');"
args=(--app "$app" --port "$port" --image "$image" --yes --path-checked)
if ((alt)); then
    args+=(--url https://video.example.test --parent-origin https://example.test --db-host postgres --db-name postgres --egress-network "$id-out")
else
    args+=(--url https://example.test/video)
fi
./install.sh install "${args[@]}" --preview
# 仅在临时库模拟原站缺少能力。即使使用 --yes，也要在创建对象前拒绝。
query 'ALTER TABLE public.scoped_admin_api_keys RENAME COLUMN policy TO test_missing_policy'
if ./install.sh install "${args[@]}" >missing.log 2>&1; then exit 1; fi
grep -q 'scoped_admin_api_keys.policy' missing.log
query 'ALTER TABLE public.scoped_admin_api_keys RENAME COLUMN test_missing_policy TO policy'
query 'ALTER TABLE public.users RENAME COLUMN balance TO test_missing_balance'
if ./install.sh install "${args[@]}" --preview >missing.log 2>&1; then exit 1; fi
grep -q 'users.balance' missing.log
query 'ALTER TABLE public.users RENAME COLUMN test_missing_balance TO balance'
[[ ! -e config/bridge-state ]]
[[ "$(query "SELECT count(*) FROM pg_namespace WHERE nspname='video_bridge'")" == 0 ]]
# 验证 PUBLIC 对原站表存在意外授权时初始化会回滚，不污染数据库。
query 'GRANT SELECT ON public.users TO PUBLIC'
if ./install.sh install "${args[@]}" >/dev/null 2>&1; then exit 1; fi
[[ "$(query "SELECT count(*) FROM pg_namespace WHERE nspname='video_bridge'")" == 0 ]]
query 'REVOKE SELECT ON public.users FROM PUBLIC'
./install.sh install "${args[@]}"
tag=$(sed -n '6p' config/bridge-state/site)
fingerprint=$(openssl dgst -sha256 config/bridge-state/bridge.json)
# 验证挂载配置确实可登录运行角色。仅通过 stdin 构造临时 PG 口令文件。
sed -n 's|.*postgres://\([^:]*\):\([^@]*\)@.*|*:5432:postgres:\1:\2|p' config/bridge-state/bridge.json |
docker exec -i "$pg" sh -ec 'umask 077; cat > /tmp/pgpass; trap "rm -f /tmp/pgpass" EXIT; PGPASSFILE=/tmp/pgpass psql -h 127.0.0.1 -w -U "$1" -d postgres -Atqc "select 1 from video_bridge.site_users"' sh "vb_run_$tag" | grep -qx 1
./install.sh install
./install.sh check
# 两种路径都要能被实际 nginx 配置解析。只验证语法，不联网。
{
    echo 'events {} http { server { listen 80;'
    cat config/bridge-state/nginx.conf
    echo '} }'
} > nginx.conf
docker run --rm --network none -v "$work/nginx.conf:/etc/nginx/nginx.conf:ro" --entrypoint nginx nginx:stable-alpine -t
[[ "$(query "SET ROLE vb_run_$tag; SELECT id FROM video_bridge.site_users")" == 1 ]]
if query "SET ROLE vb_run_$tag; SELECT id FROM public.users" 2>/dev/null; then exit 1; fi
if query "SET ROLE vb_run_$tag; UPDATE video_bridge.site_users SET balance=0" 2>/dev/null; then exit 1; fi
query "SET ROLE vb_mig_$tag; CREATE TABLE video_bridge.sample (id bigserial PRIMARY KEY, val text); RESET ROLE; SET ROLE vb_run_$tag; INSERT INTO video_bridge.sample(val) VALUES ('test');"
{
    # 待核账的订单必须阻止停机，处理完再重试。只在临时库注入并清除本测试数据。
    query "INSERT INTO video_bridge.keys(user_id,digest,prefix,name) VALUES(1,'test','test','test');
        INSERT INTO video_bridge.orders(id,user_id,key_id,fingerprint,model,resolution,reference,seconds,ratio,pricing,amount,cost,payment,status)
        VALUES ('example',1,1,'sample','demo','720p',false,5,'16:9','{}',1,1,'debit_review','failed');"
    if ./install.sh remove --yes >/dev/null 2>&1; then exit 1; fi
    ./install.sh check >/dev/null
    query "DELETE FROM video_bridge.orders WHERE id='example';"
}
./install.sh upgrade --image "$image" --yes
# 原站升级后若失去分权限密钥能力，检查和升级必须报错，卸载仍应能排空、备份。
query 'ALTER TABLE public.scoped_admin_api_keys RENAME COLUMN policy TO test_missing_policy'
if ./install.sh check >missing.log 2>&1; then exit 1; fi
grep -q 'scoped_admin_api_keys.policy' missing.log
if ./install.sh upgrade --image "$image" --yes >missing.log 2>&1; then exit 1; fi
grep -q 'scoped_admin_api_keys.policy' missing.log
./install.sh remove --yes
[[ "$(query "SELECT val FROM video_bridge.sample")" == 'test' ]]
[[ -s "$(find config/bridge-state -name '*.dump' | head -n 1)" ]]
[[ "$(query "SELECT balance=10 FROM public.users WHERE id=1")" == t ]]
[[ "$(docker inspect -f '{{.State.StartedAt}}' "$app")" == "$start" ]]
[[ "$(openssl dgst -sha256 config/bridge-state/bridge.json)" == "$fingerprint" ]]
echo '安装、幂等重跑、权限隔离、升级、卸载和原站保留检查通过。'
