# Sub2API Video Bridge

[简体中文](README.md) · **English**

Add [Artship](https://artship.top/) video generation to your Sub2API site. Your users sign in as usual, create a video key, and pay from their existing wallet. They submit jobs through your API and can watch or download the results on your site.

One Artship account lets you offer video models such as Seedance and Kling under your own domain. You choose the models and set prices per second or per video. The bridge debits the wallet at submission, tracks each job, and refunds failed jobs. It runs in a separate Docker container. You can keep Sub2API running throughout installation and skip setting up object storage.

[**Sign up at artship.top**](https://artship.top/register) · [Get an API token](https://artship.top/keys) · [Compare models and prices](https://artship.top/pricing) · [Read the Artship API docs](https://artship.top/docs/)

> **Compatibility**  We recommend stock Sub2API **v0.2.19 or later**. That release introduced scoped admin keys. The installer checks the features your site provides, so you can also run the preview on other versions and forks. Sub2API and PostgreSQL must run on the same Docker host. Enabling orders opens access to every active user.

[Install](#install) · [Set prices](#pricing) · [Generate a video](#first-video) · [Troubleshooting](#faq) · [Upgrade or uninstall](#maintenance)

![Video Center showing job progress, wallet charges, and refunds with sample data](docs/images/video-center.png)

*The bridge UI is in Chinese. This guide includes the labels you’ll see on screen. The screenshot uses sample orders and prices.*

<a name="install"></a>

## Install on an existing site

Replace `https://api.example.com` with your Sub2API origin throughout this guide. Keep the `/video` prefix. Your existing `/v1/` and `/api/` routes stay with Sub2API.

### 1. Check the host and back up your database

- On the Sub2API host, you’ll need Git, Bash, Docker, OpenSSL, curl, jq, and access to the local Docker socket. The Sub2API container also needs curl. The installer builds from source by default, so the host must be able to download dependencies.
- Sub2API and PostgreSQL 14+ must share a trusted, user-defined Docker network. PostgreSQL must listen on port `5432` inside the container and allow a local superuser connection over its Unix socket. The installer doesn’t support externally hosted databases.
- Check that HTTPS works, the `/video/` path and host port `18090` are free, and the bridge can reach Artship. Back up your Sub2API database. Use a separate checkout for each site.

<details>
<summary>Multiple containers, internal networks, and subdomains</summary>

- Use `docker ps` to identify your containers. Pass `--app NAME --pg NAME --network NAME --port 18090` to both the preview and first install if auto-detection is ambiguous.
- If the Sub2API setup wizard stored the database location outside the container environment, add `--db-host ALIAS --db-name DATABASE`. Match the host alias and database name used by Sub2API.
- For an internal-only shared network, add `--egress-network NAME` with a second user-defined network already attached to Sub2API that allows outbound traffic.
- To use a dedicated subdomain instead, replace the URL options with `--url https://video.example.com --parent-origin https://api.example.com`. Use a separate HTTPS server block and the menu URLs printed by the script. Omit `/video` from the API base and health check in this layout. Use a trusted subdomain on the same parent domain and test iframe cookies in your browser.
- The script checks database permissions and rolls back if the runtime role can access the host’s business tables directly. Review excessive PostgreSQL PUBLIC grants before retrying. The script leaves global permissions alone.

</details>

### 2. Preview the target, then install

```bash
git clone https://github.com/artshiptop/sub2api-video-bridge.git
cd sub2api-video-bridge
./install.sh install --url https://api.example.com/video --preview
```

The read-only preview checks the user and balance columns, the schema for scoped admin keys, and the custom menu field in the public settings API. **A version warning alone won’t block installation.** If a required feature is missing, check that Sub2API finished its database migrations or upgrade to a version that provides the feature.

Stock Sub2API **v0.2.19, v0.2.32, and v0.2.34** passed isolated bridge installation, upgrade, and removal tests. We also verified wallet debits and refunds on **v0.2.32**. Test login, debits, refunds, and video downloads on your staging site before going live.

Check the **Sub2API container, database, network, and public URL** in the output. If they match your site, run the commands below. The installer prompts in Chinese. Type `yes` to confirm that the path is free, then `yes` again to install.

```bash
./install.sh install --url https://api.example.com/video
./install.sh check
```

Look for **检查通过**. This confirms local health and database permissions. The installer creates a separate `video_bridge` schema, database roles, and a read-only user view in the existing database. Wallet changes go through the Sub2API admin API. **You still need to configure the reverse proxy and two menu entries.**

### 3. Route /video/ to the bridge

If Nginx runs on the host, print the generated snippet and copy its entire `location` block into the existing HTTPS `server { ... }` block.

```bash
cat config/bridge-state/nginx.conf
```

Preserve the full request path. Omit the trailing slash from the `proxy_pass` URL. If Nginx runs in Docker, connect it to the same trusted network as the bridge and replace `127.0.0.1:18090` in the snippet with the printed bridge container name followed by `:8090`. Keep the port private.

For host Nginx, check the configuration and reload it as shown below. If you use another proxy, apply the equivalent rule there. Run the final check against your public URL.

```bash
sudo nginx -t && sudo nginx -s reload
curl -fsS https://api.example.com/video/healthz
```

Expect `{"ok":true}`. This confirms that the public route reaches the bridge.

### 4. Add two menu entries in Sub2API

The first navigation from Sub2API may include a sign-in token in the query string. Make sure your CDN, proxy, and monitoring tools omit query parameters and Referer headers from their logs. **Never append keys or tokens to the menu URLs.**

In **System Settings → General → Custom Menu Pages**, add and save both entries.

| Menu name | Page URL | Visibility |
| --- | --- | --- |
| Video Center | `https://api.example.com/video/dashboard` | Regular users |
| Video Admin | `https://api.example.com/video/admin` | Administrators |

Open Video Admin from the Sub2API sidebar. Look for **全站任务** (all jobs) and **接入设置** (settings). Verify that a regular user can access only Video Center.

<a name="pricing"></a>

## Set prices and accept orders

### Which key goes where?

If you’re new to Artship, [create an account](https://artship.top/register) and check which [video models](https://artship.top/pricing) you want to offer. Artship supports text-to-video, image-to-video, and reference videos on compatible models. Your users only need an account on your own site.

| Owner | Where to create it | What it does |
| --- | --- | --- |
| Site operator | [Artship API tokens](https://artship.top/keys) | Pick a token with video model access. Enter it under **Artship 渠道 Key**. Artship bills your account for generation |
| Site operator | Sub2API → System Settings → Security → Admin access keys | Create a dedicated key for debits, refunds, and reconciliation. Enter it under **Sub2API 专用管理密钥** |
| Each user | Video Center → **视频 Key** → **创建视频 Key** | Calls your site’s video API. Users can copy the key again until they revoke it |

Under **Finance**, grant only **Read all user balances and transaction history** (`users.balance.read`) and **Add or subtract any user balance** (`users.balance.write`). Save the admin key when it appears. Avoid the legacy full-access admin API key. Keep both operator keys private.

When you enable orders or replace the admin key while orders are enabled, the bridge uses that key to read the signed-in admin’s own balance history. If the check fails, your previous settings stay in effect. You can still pause orders. This check leaves balances unchanged. Verify write access with a debit and refund on staging.

### Check the price before enabling orders

1. Open Video Admin → **接入设置**. Leave orders paused. Enter both operator keys, the purchase multiplier (**采购倍率**), and the global sales multiplier (**全局销售倍率**). Click **保存设置** to save.
2. Click **立即同步** to sync, then **查看定价** to review prices. Compare [Artship prices](https://artship.top/pricing) with your account’s billing units and actual charges. Check duration, resolution, and reference-video rates. Disable unwanted tiers under **模型定价**.
3. Refunds add money to the Sub2API wallet. Confirm that admin credits won’t trigger referral commissions. Back in settings, check **我已排除管理员充值返佣风险** to acknowledge this, then **允许全站用户提交视频任务** to enable orders for all users. Click **保存设置**.
4. Check for at least one available tier and the **接单中** badge. Complete the next section on staging before enabling orders on your live site.

**Example**  Suppose the public rate and your actual cost are both 0.40 per second in the same billing unit. Set the purchase multiplier to `1`. A sales multiplier of `1.5` sets the retail rate to 0.60 per second. A five-second job debits 3.00 and refunds 3.00 if it fails. These are sample rates. Use your Artship bill to verify actual costs.

<details>
<summary>See the settings screen and pricing rules</summary>

![Video Admin settings with sample multipliers, price sync, and order controls](docs/images/settings.png)

- Estimated unit cost equals the public base rate times the purchase multiplier. A fixed price for a tier takes priority. Otherwise, the bridge multiplies estimated cost by the model multiplier or, if unset, the global sales multiplier. It pauses tiers priced below estimated cost.
- The catalog includes only supported models with a recognized price and access through your token. It syncs every 15 minutes. A valid empty catalog removes all listings. A failed sync keeps the previous prices, but new orders stop after 24 hours without a successful sync.
- Each order saves its price and usage at submission. Amounts use eight decimal places. Only wallet funds are used. Subscription quotas stay untouched. Pausing new orders lets existing jobs finish.

</details>

<a name="first-video"></a>

## Generate your first video

Check that your Artship account can cover the job and the test user has enough wallet balance. Create a **video key** in Video Center. Run the examples in the same Bash session. Replace `base` with your site URL and paste the key at the hidden prompt to keep it out of your shell history.

### 1. List models for free

```bash
base='https://api.example.com/video'
video_api() {
  printf 'Authorization: Bearer %s\n' "$video_key" | curl -sS -H @- "$@"
}
read -rsp 'Video Key: ' video_key && printf '\n' && video_api "$base/v1/models"
```

Look for model IDs in the `data` array. Check **模型与价格** for the model and resolution below, or substitute a text-to-video model available on your site.

### 2. Submit one paid job

```bash
request_id=$(openssl rand -hex 16)
video_api "$base/v1/videos" \
  -H 'Content-Type: application/json' \
  -H "Idempotency-Key: $request_id" \
  -d '{"model":"seedance-2.5","prompt":"Rain stops. The camera glides over ripples on a lake.","duration":5,"resolution":"720p","aspect_ratio":"16:9"}'
```

Save the returned `id`. If the request times out, check **视频任务** (video jobs) first. To retry the same order, keep the same `request_id`, video key, and body. Rerun only the `video_api` command. Generating a new ID or omitting it can cause another charge.

### 3. Check progress and download

Replace `task_REPLACE_ME` with the full returned ID. Repeat the query about every 10 seconds, or open **视频任务 → 详情** in Video Center to watch or download the video.

```bash
task_id='task_REPLACE_ME'
video_api "$base/v1/videos/$task_id"
```

Wait for `status` to become `completed` before downloading. If it becomes `failed`, check `error.message` and the payment status in Video Center.

```bash
video_api --fail "$base/v1/videos/$task_id/content" -o video.mp4
unset video_key
```

**Before going live**, verify that a regular user can play a completed video and was charged once. Check that a debited job that failed generation has zero net spend after refund. Compare the Sub2API wallet history, bridge orders, and Artship bill. Retest any existing text and image endpoints on the host site.

<details>
<summary>API routes, Ark format, and reference videos</summary>

Append each path to `base`. Use the same video key that created the job.

| Purpose | Request |
| --- | --- |
| Models | `GET /v1/models` |
| OpenAI video format | `POST /v1/videos` · `GET /v1/videos/{id}` |
| Ark format | `POST /seedance-relay/api/v3/contents/generations/tasks` · `GET /seedance-relay/api/v3/contents/generations/tasks/{id}` |
| Download or inspect | `GET` or `HEAD /v1/videos/{id}/content` with single-range support |

Set the Ark SDK base URL to `https://api.example.com/video/seedance-relay/api/v3`. This equivalent body is an alternative to the OpenAI request above. Submit through one endpoint only.

```json
{
  "model": "seedance-2.5",
  "duration": 5,
  "resolution": "720p",
  "ratio": "16:9",
  "content": [{"type": "text", "text": "Rain stops. The camera glides over ripples on a lake."}]
}
```

- Creation accepts JSON up to 1 MiB. Use integer `duration` in seconds and `resolution`. Ordinary generation defaults to five seconds and 720p, except Kling 4.5, which defaults to 480p. Avoid `seconds` and `size`.
- Supply reachable media URLs. Use the `videos` array for OpenAI format. For Ark, add `{"type":"video_url","role":"reference_video","video_url":{"url":"https://example.org/input.mp4"}}` to `content`. For `omni_reference_task_type` of `edit` or `extend`, supply one source video, a prompt, and an adaptive aspect ratio. Specify the original duration for edits or the additional seconds for extensions. See the [Artship video API](https://artship.top/docs/#request).
- Read `video_url` for OpenAI `completed` jobs and `content.video_url` for Ark `succeeded` jobs. The returned path already includes the deployment prefix. Prepend only your site’s scheme and host. Send video keys only to your own site.

</details>

<a name="faq"></a>

## Troubleshooting

| Symptom | What to check |
| --- | --- |
| Preview can’t find the database | Check container names with `docker ps`. Wizard installs may need `--db-host` and `--db-name`. See the network options in [step 1](#install) |
| The local check passes but the public route returns 404 or 502 | Run `curl -fsS http://127.0.0.1:18090/video/healthz` on the host. If it works, check the proxy prefix and make sure a containerized proxy isn’t pointing to its own loopback |
| Login prompt or HTTP 401 | Reopen the panel from the Sub2API menu. For API calls, check that the video key is active. Replace legacy keys marked **需重建** |
| No models | Check **接单中**, the Artship token’s model permissions, last sync, multipliers, and tier switches. Pausing orders hides the user-facing catalog |
| Creation returns 409 or 502 | A 409 may mean the same request ID is still submitting or the parameters changed. For 502, check the job and payment status before retrying |
| No video entry in Sub2API usage logs | Debits and refunds appear as admin balance adjustments. See **消费记录** in Video Center for details. The bridge doesn’t automatically populate native model usage logs |
| Artship needs a job ID | In **全站任务**, search by the full local or upstream ID. Open **详情** and share the upstream Task ID and error code. The upstream ID may be missing if the submission was interrupted |

<details>
<summary>How do I handle a payment that needs review?</summary>

The bridge schedules a refund for a debited order if creation or generation fails, after 20 consecutive failed status checks, or at the 24-hour job limit. It won’t resubmit a job if acceptance is uncertain. You may still incur an upstream cost. Late success after a refund won’t charge the user again.

The job detail view shows the Artship error code, type, and message when available. It hides sensitive values and falls back to a local explanation when the channel provides none. Both status APIs return the same error details.

For **待核实** (needs review), go to **异常订单** and click **核查原站流水**. Match the operation ID, user, direction, and amount. A balance change, HTTP 500, or missing entry alone is inconclusive. Keep the case open until you have evidence. Document manual decisions without including secrets.

- A confirmed debit without a submitted job triggers a refund. Confirming that no debit occurred closes the order.
- If the refund already posted, confirm it to update the local record. Retry a refund only after verifying that the original credit never posted.

</details>

<details>
<summary>What happens after a restart? How long are videos available?</summary>

Keep the database and original configuration. The bridge resumes polling queued and running jobs with a saved upstream ID. An interrupted poll can take about two minutes to resume. If the process is killed after a debit but before the task ID is saved, the bridge schedules a refund after about three minutes. For planned restarts, use `docker restart --timeout 150 CONTAINER_NAME` to let active submissions finish.

The bridge streams files without archiving them. Each transfer is limited to 1 GiB and 10 minutes. Your server carries the outbound traffic. Download files before upstream retention expires or the original channel becomes unavailable. Admins can play and download completed, paid videos from all users. Admin access is audited. Playback and downloads don’t create new charges.

Panel sessions can remain active after signing out of Sub2API, for up to 30 minutes from panel login. Reopen the panel from Sub2API after a restart. On shared devices, sign out of the video panel before signing out of Sub2API. Revoke API keys separately.

</details>

<a name="maintenance"></a>

## Upgrade or uninstall

Work in the original checkout. **Keep encrypted backups of the Sub2API database and `config/bridge-state/` together.** The directory contains the master key needed for decryption. Keep it out of Git. Settle active jobs before switching Artship tokens. Older downloads may still need the original credentials.

| Operation | Command and result |
| --- | --- |
| Check | `./install.sh check`. To repeat an installation, run `./install.sh install` without the URL |
| Upgrade | Update your checkout, then run `./install.sh upgrade`. Verify the installation and manually enable orders again |
| Uninstall | Run `./install.sh remove`, then remove the proxy rule and menus. Database objects, ledger, configuration, and backups remain |

Upgrades and removal pause new orders. If any jobs or payments are unresolved, the old container stays running. Resolve them before retrying. The [maintenance reference](deploy/README.md) contains additional details in Chinese.

<details>
<summary>Local development, tests, and other providers</summary>

Use Go 1.25+, Node.js 22+, Docker, and Chrome. Build the web assets first because Go embeds them.

```bash
(cd web && npm ci && npm run build && npm test && npm run test:browser)
go test -race ./...
go vet -tags integration ./...
go test -count=1 -race -tags integration ./...
docker build -t video-bridge:local .
./deploy/test-install.sh video-bridge:local
./deploy/test-install.sh video-bridge:local --internal
```

Integration tests use a temporary PostgreSQL database and simulated services. Installer tests start isolated Sub2API, PostgreSQL, and Redis containers. Add `--sub2api=0.2.34` after the bridge image name to select a Sub2API release. Browser tests cover media errors by default. For playback, run `cd web && npm run test:browser -- --mp4 /path/to/sample.mp4`. For a read-only check of the public Artship catalog, run `go test ./internal/artship -v -run TestPublicPricing -public-pricing` from the project root.

Artship is the only maintained provider. To add another, implement the [Provider interface](internal/contract/provider.go) using the [Artship adapter](internal/artship) as a reference. Replace the constructor in [main.go](main.go) and rebuild. Reuse the [order and wallet logic](internal/core) and [Sub2API client](internal/platform). Adapters run in the same process, so review media URLs, redirects, and credential handling before release. Update the provider labels in the UI too.

</details>
