-- 由站长授权的数据库管理员在全新安装时执行。若同名 Schema 已存在，整笔事务回滚。
-- 安装脚本在同一个 psql 会话中设置三个随机标识并使用 \password 设密。
SET LOCAL search_path = pg_catalog;
CREATE SCHEMA video_bridge;
COMMENT ON SCHEMA video_bridge IS :'marker';
REVOKE ALL ON SCHEMA video_bridge FROM PUBLIC;
CREATE ROLE :"runtime" LOGIN NOSUPERUSER NOINHERIT NOCREATEDB NOCREATEROLE NOREPLICATION NOBYPASSRLS;
CREATE ROLE :"migrator" NOLOGIN NOSUPERUSER NOINHERIT NOCREATEDB NOCREATEROLE NOREPLICATION NOBYPASSRLS;
GRANT CONNECT ON DATABASE :"DBNAME" TO :"runtime", :"migrator";
GRANT USAGE ON SCHEMA video_bridge TO :"runtime";
GRANT USAGE, CREATE ON SCHEMA video_bridge TO :"migrator";
ALTER ROLE :"runtime" IN DATABASE :"DBNAME" SET search_path = pg_catalog, video_bridge;
ALTER ROLE :"migrator" IN DATABASE :"DBNAME" SET search_path = video_bridge, pg_catalog;

-- 视图由安装管理员持有，不授予运行角色和迁移角色替换权限。
CREATE VIEW video_bridge.site_users WITH (security_barrier=true) AS
  SELECT id::bigint AS id, role::text AS role, status::text AS status, deleted_at, balance::numeric AS balance
  FROM public.users;
REVOKE ALL ON video_bridge.site_users FROM PUBLIC;
GRANT SELECT ON video_bridge.site_users TO :"runtime", :"migrator";

-- 仅影响迁移角色今后创建的业务对象，不授予视图写权限。
ALTER DEFAULT PRIVILEGES FOR ROLE :"migrator" IN SCHEMA video_bridge
  GRANT SELECT, INSERT, UPDATE, DELETE ON TABLES TO :"runtime";
ALTER DEFAULT PRIVILEGES FOR ROLE :"migrator" IN SCHEMA video_bridge
  GRANT USAGE, SELECT ON SEQUENCES TO :"runtime";
