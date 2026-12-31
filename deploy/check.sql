-- 检查对象归属和实际有效权限，包含通过 PUBLIC 继承的授权。
SET search_path = pg_catalog;
SELECT
  obj_description('video_bridge'::regnamespace, 'pg_namespace') = :'marker'
  AND (SELECT NOT rolcanlogin AND NOT rolsuper AND NOT rolcreaterole FROM pg_roles WHERE rolname = :'migrator')
  AND (SELECT rolcanlogin AND NOT rolsuper AND NOT rolcreaterole FROM pg_roles WHERE rolname = :'runtime')
  AND has_table_privilege(:'migrator','video_bridge.site_users','SELECT')
  AND has_table_privilege(:'runtime','video_bridge.site_users','SELECT')
  AND NOT has_schema_privilege(:'runtime','public','CREATE')
  AND NOT has_schema_privilege(:'migrator','public','CREATE')
  AND NOT has_table_privilege(:'migrator','video_bridge.site_users','INSERT,UPDATE,DELETE,TRUNCATE')
  AND NOT has_table_privilege(:'runtime','video_bridge.site_users','INSERT,UPDATE,DELETE,TRUNCATE')
  AND NOT has_schema_privilege(:'runtime','video_bridge','CREATE')
  AND NOT EXISTS (
    SELECT 1 FROM pg_class c JOIN pg_namespace n ON c.relnamespace=n.oid
    CROSS JOIN (VALUES (:'runtime'::name),(:'migrator'::name)) AS r(who)
    WHERE n.nspname='public' AND c.relkind IN ('r','p','v','m','f')
      AND (has_any_column_privilege(who,c.oid,'SELECT,INSERT,UPDATE,REFERENCES')
           OR has_table_privilege(who,c.oid,'DELETE,TRUNCATE,TRIGGER'))
  ) AS safe;
