# Sub2API Video Bridge

**简体中文** · [English](README.en.md)

给你的 Sub2API 加上 [Artship](https://artship.top/) 视频生成。用户沿用原来的账号和余额，创建视频 Key 后就能通过 API 提交任务，在站内看进度、播放和下载成片。

站长只需接入一个 Artship 账号，就可以在自己的域名下提供 Seedance、Kling 等视频模型。你决定卖哪些模型、每秒或每条收多少钱。Bridge 负责预扣余额、跟踪任务和失败退款。它单独跑在一个 Docker 容器里，无需修改或重启 Sub2API，也不用配置对象存储。

[**注册 artship.top**](https://artship.top/register) · [创建 API 令牌](https://artship.top/keys) · [查看模型和价格](https://artship.top/pricing) · [阅读 Artship API 文档](https://artship.top/docs/)

> **适用范围**　建议使用原版 Sub2API **v0.2.19 或更高版本**，从这一版起可以给管理密钥单独授权。安装器按实际功能检查，其他版本和二开版也可以先跑预检。原站和 PostgreSQL 须运行在同一台 Docker 主机上。接单开关对全站生效。

[安装到现有站点](#install) · [配置价格和接单](#pricing) · [生成第一条视频](#first-video) · [常见问题](#faq) · [升级与卸载](#maintenance)

![视频中心里可以同时看到生成进度、扣款和退款状态，截图使用测试数据](docs/images/video-center.png)

*用户在「视频中心」看自己的任务。图中是测试数据，价格以各站设置为准。*

<a name="install"></a>

## 安装到现有站点

下面以 `https://api.example.com` 为原站地址。把它换成你的域名，保留 `/video` 前缀。原来的 `/v1/` 和 `/api/` 继续交给 Sub2API。

### 1. 检查环境，备份数据库

- 在原站主机上准备 Git、Bash、Docker、OpenSSL、curl 和 jq。原站容器内也需要 curl。当前账号需要能操作本机 Docker。脚本默认从源码构建镜像，主机需要能下载构建依赖。
- 原站和 PostgreSQL 14+ 容器必须共享一个可信的自定义 Docker 网络。数据库容器内端口为 `5432`，安装器需要通过容器内的本地套接字以数据库超级用户登录。暂不支持外部托管数据库。
- 确认 HTTPS 已可用，`/video/` 和宿主机端口 `18090` 未被占用，Bridge 可以访问 Artship。先备份原站数据库，每个站点保留一份独立的项目目录。

### 2. 预检，再安装

```bash
git clone https://github.com/artshiptop/sub2api-video-bridge.git
cd sub2api-video-bridge
./install.sh install --url https://api.example.com/video --preview
```

预检只读检查用户和余额字段、分权限管理密钥的表结构，以及公开设置接口里的自定义菜单。**看到版本提示仍可继续**。如果提示缺少必要功能，请先检查原站是否完成数据库迁移，或升级到支持该功能的版本。

原版 **v0.2.19、v0.2.32、v0.2.34** 已通过隔离环境的安装、升级和卸载测试。其中 **v0.2.32** 还实测过原站钱包扣款和退款。正式开放前，请在自己的测试站验证登录、扣款、退款和取片。

核对输出中的**原站容器、数据库、网络和对外地址**。同一台机器有多个站点时，按提示选对容器，或用[安装参数](deploy/README.md#部署)明确指定。确认无误后运行下面两条命令，按提示输入 `yes`。

```bash
./install.sh install --url https://api.example.com/video
./install.sh check
```

看到「检查通过」说明本机服务和数据库权限正常。安装器会在原库创建独立的 `video_bridge` Schema、数据库角色和只读用户视图。扣款与退款通过 Sub2API 管理接口完成。**反向代理和两个菜单需要你手动添加。**

### 3. 把 /video/ 转发给 Bridge

如果 Nginx 跑在宿主机上，查看安装器生成的配置，把整个 `location` 块放进原站的 HTTPS `server { ... }` 中。

```bash
cat config/bridge-state/nginx.conf
```

保留完整的 `/video/` 路径，`proxy_pass` 地址末尾不要加斜杠。若 Nginx 也跑在容器里，让它和 Bridge 加入同一可信网络，把片段中的 `127.0.0.1:18090` 换成安装器输出的外挂容器名加 `:8090`。端口无需对公网开放。

宿主机 Nginx 可按下面的方式检查并重载。使用其他反代时，在对应服务里应用配置，再从外部检查最后一个地址。

```bash
sudo nginx -t && sudo nginx -s reload
curl -fsS https://api.example.com/video/healthz
```

返回 `{"ok":true}` 就说明公网路径已接通。若要使用独立子域名，安装前先看[独立域名和网络配置](deploy/README.md#部署)。

### 4. 在 Sub2API 里加两个菜单

先确认 CDN、反向代理和监控服务不会记录菜单请求的查询参数或 Referer。Sub2API 可能在首次打开页面时附带登录令牌。菜单地址只填下表中的 URL，**不要手动拼接令牌或密钥**。

进入 **系统设置 → 通用设置 → 自定义菜单页面**，添加两项并保存。

| 菜单名称 | 页面 URL | 可见角色 |
| --- | --- | --- |
| 视频中心 | `https://api.example.com/video/dashboard` | 普通用户 |
| 视频管理 | `https://api.example.com/video/admin` | 管理员 |

从原站侧边栏点开「视频管理」，能看到「全站任务」和「接入设置」即可。普通用户应只能进入「视频中心」。

<a name="pricing"></a>

## 配置价格和接单

### 先分清三把 Key

还没有 Artship 账号？可以先[注册](https://artship.top/register)，在[模型广场](https://artship.top/pricing)挑选适合你用户的模型。文生视频、图生视频、参考视频等能力因模型而异。用户只需要你站上的账号。

| 谁来创建 | 在哪里创建 | 用途 |
| --- | --- | --- |
| 站长 | [Artship → API 令牌](https://artship.top/keys) | 选择有视频模型权限的令牌，填入「Artship 渠道 Key」。采购费用从你的 Artship 账号结算 |
| 站长 | Sub2API → 系统设置 → 安全与认证 → 管理员访问密钥 | 创建专用管理密钥，填入「Sub2API 专用管理密钥」，用于扣款、退款和对账 |
| 每位用户 | 视频中心 → 视频 Key → 创建视频 Key | 调用你站点的视频 API。用户可以随时回来复制，撤销后失效 |

在 Sub2API 创建管理密钥时，只勾选「财务」下的 **读取全站用户余额及流水**（`users.balance.read`）和 **增减任意用户余额**（`users.balance.write`）。保存好首次显示的密钥。不要使用旧版全权管理员 API Key，也不要把站长的两把密钥发给用户。

开启接单或在接单中更换管理密钥时，外挂会用这把密钥读取当前管理员本人的余额流水。读取失败会保留原设置，仍可暂停接单。检查不改余额，写权限要通过测试站实际扣款和退款来确认。

### 先核价，再开放

1. 打开 **视频管理 → 接入设置**，先保持暂停。填入站长的两把密钥、采购倍率和全局销售倍率，点「保存设置」。
2. 点「立即同步」→「查看定价」。对照 [Artship 模型价格](https://artship.top/pricing) 和你的渠道账单，核对结算单位、分辨率、时长和参考视频价格。到「模型定价」停用不准备出售的档位。
3. 确认原站的管理员充值返佣已关闭，或已排除退款触发返佣的风险。回到「接入设置」，勾选「我已排除管理员充值返佣风险」和「允许全站用户提交视频任务」，再点「保存设置」。
4. 确认可售档位大于 0，页面显示「接单中」。先在测试站走完下方流程，再在正式站开放。

**倍率怎么算？** 假设公开基准价是每秒 0.40，渠道实际按相同单位收 0.40，采购倍率就填 `1`。全局销售倍率填 `1.5`，用户每秒付 0.60，生成 5 秒预扣 3.00，失败后原路退回 3.00。数字只用于演示。采购价是估算值，实际支出看 Artship 账单。

<details>
<summary>查看接入设置截图和定价规则</summary>

![管理员填写渠道密钥、设置倍率、同步价表和开启接单的位置，使用测试数据](docs/images/settings.png)

- 预计采购单价 = 公开基准价 × 采购倍率。售价优先用档位固定价，其次用预计采购单价 × 模型倍率，最后用预计采购单价 × 全局销售倍率。低于预计采购价的档位会暂停。
- 只有渠道 Key 已授权、Bridge 已支持且价格可识别的模型才会进入目录。价表每 15 分钟同步，明确返回空目录会下架全部模型。同步失败时暂用旧价，超过 24 小时未成功同步就停止接新单。
- 下单时保存当时的价格和用量，金额保留 8 位小数。用户只扣钱包余额，套餐额度不参与。暂停接单后，旧任务继续结算。

</details>

<a name="first-video"></a>

## 生成第一条视频

确认 Artship 账号和测试用户的钱包余额都够用，再从「视频中心」创建**视频 Key**。在同一个 Bash 终端依次执行下面的示例。请先把 `base` 换成你自己的站点地址。密钥在提示时输入，不要把它写进命令历史。

### 第一步，列出模型，不扣费

```bash
base='https://api.example.com/video'
video_api() {
  printf 'Authorization: Bearer %s\n' "$video_key" | curl -sS -H @- "$@"
}
read -rsp 'Video Key: ' video_key && printf '\n' && video_api "$base/v1/models"
```

返回的 `data` 数组里应有可用的模型 ID。确认「模型与价格」里有下面的模型和档位，或者换成你已开通的文生视频模型。

### 第二步，提交一条会扣费的任务

```bash
request_id=$(openssl rand -hex 16)
video_api "$base/v1/videos" \
  -H 'Content-Type: application/json' \
  -H "Idempotency-Key: $request_id" \
  -d '{"model":"seedance-2.5","prompt":"雨停了，湖面泛起涟漪，镜头缓缓向前。","duration":5,"resolution":"720p","aspect_ratio":"16:9"}'
```

记下响应中的 `id`。若请求超时，先查「视频任务」。要重试同一笔订单，保留原来的 `request_id`、视频 Key 和请求参数，只重跑 `video_api` 命令。重新生成编号或省略编号可能再次扣费。

### 第三步，查进度、取成片

把 `task_REPLACE_ME` 换成上一步返回的完整 ID。可以间隔约 10 秒重复查询，也可以直接去「视频中心 → 视频任务 → 详情」播放和下载。

```bash
task_id='task_REPLACE_ME'
video_api "$base/v1/videos/$task_id"
```

等 `status` 变成 `completed` 再下载。若为 `failed`，查看 `error.message` 和页面上的账务状态。

```bash
video_api --fail "$base/v1/videos/$task_id/content" -o video.mp4
unset video_key
```

**开放前再核对一次**　用普通用户确认成片可播放、钱包只扣一次。对一笔已预扣且生成失败的订单，确认退款后净支出为零。将原站余额流水、视频管理订单与 Artship 账单逐笔核对，并复测原站已有的文本和图片接口。

<details>
<summary>API 路径、方舟格式和参考视频</summary>

以下路径都接在 `base` 后面。API 请求使用创建任务的同一把视频 Key。

| 用途 | 请求 |
| --- | --- |
| 模型 | `GET /v1/models` |
| OpenAI 视频格式 | `POST /v1/videos` · `GET /v1/videos/{id}` |
| 方舟格式 | `POST /seedance-relay/api/v3/contents/generations/tasks` · `GET /seedance-relay/api/v3/contents/generations/tasks/{id}` |
| 下载或检查成片 | `GET` 或 `HEAD /v1/videos/{id}/content`，支持单段 Range |

方舟 SDK 的 Base URL 填 `https://api.example.com/video/seedance-relay/api/v3`。下面是同一个例子的另一种写法，选择一个入口提交即可。

```json
{
  "model": "seedance-2.5",
  "duration": 5,
  "resolution": "720p",
  "ratio": "16:9",
  "content": [{"type": "text", "text": "雨停了，湖面泛起涟漪，镜头缓缓向前。"}]
}
```

- 创建只接受 JSON，最大 1 MiB。普通生成默认 5 秒，使用整数秒 `duration` 和 `resolution`。Kling 4.5 默认 480p，其他模型默认 720p。不要用 `seconds` 或 `size` 代替。
- 参考素材使用可访问的 URL。OpenAI 格式用 `videos` 数组，方舟格式在 `content` 中加入 `{"type":"video_url","role":"reference_video","video_url":{"url":"https://example.org/input.mp4"}}`。编辑和延长用 `omni_reference_task_type` 的 `edit` 或 `extend`，提供一条原视频、提示词和自适应画幅，`duration` 分别填原片秒数或新增秒数。详见 [Artship 视频接口](https://artship.top/docs/#request)。
- OpenAI 格式成功时读取 `video_url`，方舟格式为 `succeeded` 时读取 `content.video_url`。返回值已包含站点路径，拼接协议和域名即可，避免重复加 `/video`。只向自己的站点发送视频 Key。

</details>

<a name="faq"></a>

## 常见问题

| 遇到的情况 | 先看哪里 |
| --- | --- |
| 预检找不到数据库 | 在原站主机用 `docker ps` 核对容器名。向导安装的站点可能需要 `--db-host` 和 `--db-name`。网络隔离时查看[安装参数](deploy/README.md#部署) |
| 本机检查通过，公网返回 404 或 502 | 在宿主机运行 `curl -fsS http://127.0.0.1:18090/video/healthz`。若正常，检查反代是否保留前缀、容器内是否误用了宿主机回环地址 |
| 页面提示重新登录，或 API 返回 401 | 网页从原站菜单重新进入。API 使用视频 Key，检查是否已停用或撤销。标记「需重建」的旧 Key 只能重新创建 |
| 模型列表为空 | 检查「接单中」、渠道令牌的模型授权、同步时间、倍率和档位开关。暂停接单时，用户查询到的列表为空 |
| 创建返回 409 或 502 | 409 可能是同编号订单仍在提交或参数不同。502 时查看任务和账务状态，先别换编号重下 |
| 原站使用记录里没有视频 | 原站钱包以管理员调账记录扣退。视频明细在「视频中心 → 消费记录」，不会自动写入 Sub2API 原生模型使用日志 |
| 生成失败要联系 Artship | 在「视频管理 → 全站任务」按完整的本站或上游 Task ID 搜索。打开详情，提供上游 Task ID 和错误码。提交中断时可能没有上游编号 |

<details>
<summary>扣款、退款和待核实订单怎么处理？</summary>

创建失败、明确生成失败、连续 20 次查单失败或总时长达到 24 小时，后台会对已扣款订单登记退款。提交结果未知时不自动重发，站长可能仍有采购成本。退款后即使上游迟到成功，也不会再扣用户余额。

在任务详情中可以查看和复制 Artship 返回的错误码、类型和说明。Bridge 会隐藏敏感信息，渠道未提供说明时显示本地提示。两种查单接口返回相同的错误信息。

若页面显示「待核实」，到「视频管理 → 异常订单」点「核查原站流水」。逐项核对操作号、用户、方向和金额。仅凭余额变化、HTTP 500 或查不到记录，无法确认资金是否入账。证据不足就保留待核实状态。人工确认时附上凭证说明，不要写入密钥。

- 已扣但未派单会触发退款。确认原站未扣款则结束订单。
- 已退只补记本地状态。只有核实原退款确实未执行，才可重新发起退款。

</details>

<details>
<summary>重启会丢任务吗？视频保存多久？</summary>

保留数据库和原配置后，已保存上游任务号的排队、生成中订单会自动恢复查询。重启恰好打断查单时，通常要等约两分钟。已扣款但任务号还没保存就强制停机，约三分钟后会按提交中断处理并登记退款。计划重启可用 `docker restart --timeout 150 容器名` 给提交请求留出时间。

视频由 Bridge 转发，不在本地存档。单文件上限 1 GiB，取流最长 10 分钟，出站带宽由站长承担。上游文件过期或原渠道失效后可能无法再下载，请及时保存。管理员可以在全站任务详情播放或下载已完成且已扣费的成片，访问会留下审计记录。播放和下载不会再次扣款。

仅退出 Sub2API 后，视频面板仍可能保持登录，最长从打开面板起算 30 分钟。重启后要从原站菜单重新进入。共享设备上先退出视频面板，再退出 Sub2API。视频 Key 需要单独撤销。

</details>

<a name="maintenance"></a>

## 升级与卸载

在原项目目录执行。**先加密备份原站数据库和 `config/bridge-state/`**。后者包含解密所需的主密钥，不能提交到 Git。换 Artship 渠道 Key 前先结清在途单，旧订单可能仍需原渠道凭据才能取片。

| 操作 | 命令和结果 |
| --- | --- |
| 检查现有安装 | `./install.sh check`。重复安装用 `./install.sh install`，无需再传地址 |
| 升级 | 更新本地源码后执行 `./install.sh upgrade`。检查通过后在管理页手动恢复接单 |
| 卸载 | `./install.sh remove`。自行移除反代和菜单，保留数据库对象、账本、配置和备份 |

升级和卸载会先暂停新单。有未结订单或待核账记录时，原容器继续运行。处理完再重试。详见[安装与维护](deploy/README.md)。

<details>
<summary>本地开发、测试与适配其他视频服务</summary>

使用 Go 1.25+、Node.js 22+、Docker 和 Chrome。Go 会嵌入前端资源，请先构建网页。

```bash
(cd web && npm ci && npm run build && npm test && npm run test:browser)
go test -race ./...
go vet -tags integration ./...
go test -count=1 -race -tags integration ./...
docker build -t video-bridge:local .
./deploy/test-install.sh video-bridge:local
./deploy/test-install.sh video-bridge:local --internal
```

集成测试使用临时 PostgreSQL 和模拟接口。安装测试会启动独立的原版 Sub2API、PostgreSQL 和 Redis，可在镜像名后加 `--sub2api=0.2.34` 指定原站版本。浏览器默认覆盖取片异常，播放测试可运行 `cd web && npm run test:browser -- --mp4 /path/to/sample.mp4`。只读检查 Artship 公开价表可在根目录运行 `go test ./internal/artship -v -run TestPublicPricing -public-pricing`。

目前只维护 Artship。适配其他渠道时，参考 [Artship 实现](internal/artship)，实现 [Provider 接口](internal/contract/provider.go)，在 [main.go](main.go) 替换构造器并重新构建。[订单和钱包](internal/core) 与 [Sub2API 接口](internal/platform) 可复用。适配器与核心同进程运行，发布前请审查媒体地址、跳转和凭据转发，并更新页面中的供应商说明。

</details>
