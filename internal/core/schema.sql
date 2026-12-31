-- 只迁移外挂数据。原站用户视图由安装者建立，运行账户没有原站写权限。
SET LOCAL search_path = pg_catalog, video_bridge;
CREATE TABLE IF NOT EXISTS video_bridge.settings (
 singleton boolean PRIMARY KEY DEFAULT true CHECK (singleton),
 enabled boolean NOT NULL DEFAULT false, rebate_safe boolean NOT NULL DEFAULT false,
 purchase_multiplier numeric NOT NULL DEFAULT 0, sale_multiplier numeric NOT NULL DEFAULT 1,
 artship_key text NOT NULL DEFAULT '', admin_key text NOT NULL DEFAULT '',
 last_sync timestamptz, sync_error text NOT NULL DEFAULT '', next_sync timestamptz NOT NULL DEFAULT now(),
 revision bigint NOT NULL DEFAULT 0
);
INSERT INTO video_bridge.settings DEFAULT VALUES ON CONFLICT DO NOTHING;
CREATE TABLE IF NOT EXISTS video_bridge.keys (
 id bigserial PRIMARY KEY, user_id bigint NOT NULL, digest text NOT NULL UNIQUE,
 prefix text NOT NULL,name text NOT NULL,
 -- 明文 Key 只在创建或显式查看时经过 HTTPS 返回，数据库保存 AES-GCM 密文。
 encrypted_secret text NOT NULL DEFAULT '',
 status text NOT NULL DEFAULT 'active' CHECK(status IN ('active','disabled','revoked')),
 created_at timestamptz NOT NULL DEFAULT now()
);
ALTER TABLE video_bridge.keys ADD COLUMN IF NOT EXISTS encrypted_secret text NOT NULL DEFAULT '';
CREATE INDEX IF NOT EXISTS keys_owner ON video_bridge.keys(user_id,id);
CREATE TABLE IF NOT EXISTS video_bridge.tiers (
 model text NOT NULL,resolution text NOT NULL,reference boolean NOT NULL,
 unit text NOT NULL CHECK(unit IN ('task','second')), base_price numeric NOT NULL CHECK(base_price>0),
 available boolean NOT NULL DEFAULT true, enabled boolean NOT NULL DEFAULT true,
 fixed_price numeric, PRIMARY KEY(model,resolution,reference)
);
CREATE TABLE IF NOT EXISTS video_bridge.markups (model text PRIMARY KEY,multiplier numeric);
CREATE TABLE IF NOT EXISTS video_bridge.orders (
 id text PRIMARY KEY,user_id bigint NOT NULL,key_id bigint NOT NULL REFERENCES video_bridge.keys(id),
 nonce text, fingerprint text NOT NULL, UNIQUE(key_id,nonce),
 model text NOT NULL, resolution text NOT NULL,reference boolean NOT NULL,seconds integer NOT NULL,
 ratio text NOT NULL, pricing jsonb NOT NULL, amount numeric(20,8) NOT NULL CHECK(amount>0),cost numeric(20,8) NOT NULL,
 payment text NOT NULL CHECK(payment IN ('pending','debited','rejected','refunding','refunded','debit_review','refund_review')),
 status text NOT NULL CHECK(status IN ('queued','in_progress','submitting','completed','failed')),
 progress integer NOT NULL DEFAULT 0, message text NOT NULL DEFAULT '', error_code text NOT NULL DEFAULT '',
 upstream_id text NOT NULL DEFAULT '', media text NOT NULL DEFAULT '', failures integer NOT NULL DEFAULT 0,
 created_at timestamptz NOT NULL DEFAULT now(), updated_at timestamptz NOT NULL DEFAULT now(),
 due timestamptz, lease bigint NOT NULL DEFAULT 0, risk boolean NOT NULL DEFAULT false
);
CREATE INDEX IF NOT EXISTS orders_list ON video_bridge.orders(user_id,created_at DESC,id);
CREATE INDEX IF NOT EXISTS orders_recent ON video_bridge.orders(created_at DESC,id);
CREATE INDEX IF NOT EXISTS orders_upstream_id ON video_bridge.orders(upstream_id);
CREATE INDEX IF NOT EXISTS orders_work ON video_bridge.orders(due) WHERE due IS NOT NULL;
CREATE TABLE IF NOT EXISTS video_bridge.events (
 order_id text NOT NULL REFERENCES video_bridge.orders(id), operation text NOT NULL CHECK(operation IN ('subtract','add')),
 amount numeric(20,8) NOT NULL CHECK(amount>0), status text NOT NULL CHECK(status IN ('pending','confirmed','review','rejected')),
 ref text NOT NULL UNIQUE, created_at timestamptz NOT NULL DEFAULT now(), updated_at timestamptz NOT NULL DEFAULT now(),
 PRIMARY KEY(order_id,operation)
);
CREATE TABLE IF NOT EXISTS video_bridge.audit (
 id bigserial PRIMARY KEY, actor bigint NOT NULL, action text NOT NULL, detail text NOT NULL,
 created_at timestamptz NOT NULL DEFAULT now()
);
-- 保存订单所用的加密渠道凭据，换渠道后已完成的受保护内容仍按原归属取片。
ALTER TABLE video_bridge.orders ADD COLUMN IF NOT EXISTS channel_key text NOT NULL DEFAULT '';
ALTER TABLE video_bridge.orders ADD COLUMN IF NOT EXISTS error_type text NOT NULL DEFAULT '';
ALTER TABLE video_bridge.tiers ADD COLUMN IF NOT EXISTS duration text NOT NULL DEFAULT '';
ALTER TABLE video_bridge.events ADD COLUMN IF NOT EXISTS credential_id text NOT NULL DEFAULT '';
-- 早期版本的旧单没有独立快照，沿用升级前最后配置的凭据。
UPDATE video_bridge.orders SET channel_key = (SELECT artship_key FROM video_bridge.settings WHERE singleton)
 WHERE channel_key='' AND (status='completed' OR due IS NOT NULL);
