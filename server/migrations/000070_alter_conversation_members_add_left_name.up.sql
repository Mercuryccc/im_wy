-- 退出、被移出、群解散时的群名：离开以后看到的一直是它，群再改名看不到（docs/api/http/convs.md）。在群里时为 NULL，加这一列以前离开的也是。
ALTER TABLE conversation_members ADD COLUMN left_name VARCHAR(64) NULL;
