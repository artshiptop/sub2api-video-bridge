-- 只读系统目录，不读取用户、管理密钥或账本数据。只约束视图依赖的列及必要的原站能力。
SET search_path = pg_catalog;
WITH required(tbl, col, types, feature) AS (
    VALUES
        ('users', 'id', ARRAY['bigint'], '用户编号'),
        ('users', 'status', ARRAY['text','character varying'], '用户状态'),
        ('users', 'role', ARRAY['text','character varying'], '用户角色'),
        ('users', 'deleted_at', ARRAY['timestamp with time zone','timestamp without time zone'], '用户删除时间'),
        ('users', 'balance', ARRAY['numeric'], '钱包余额'),
        ('scoped_admin_api_keys', 'policy', ARRAY['jsonb','json'], '分权限管理员密钥（原版 v0.2.19 起提供）')
)
SELECT feature || ' public.' || tbl || '.' || col || '（需要 ' || array_to_string(types, ' 或 ') || '）'
FROM required r
WHERE NOT EXISTS (
    SELECT 1 FROM information_schema.columns c
    WHERE c.table_schema='public' AND c.table_name=r.tbl AND c.column_name=r.col AND c.data_type=ANY(r.types)
)
ORDER BY tbl, col;
