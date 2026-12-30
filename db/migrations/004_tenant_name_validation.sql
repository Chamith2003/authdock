-- Run on a UTF8 database. Validate existing rows atomically, never rewrite names.
-- PostgreSQL text already excludes NUL. C collation makes the C0/C1 ranges
-- independent of the OS locale. The remaining characters are Unicode spaces.
BEGIN;
ALTER TABLE public.tenants ADD CONSTRAINT tenants_name_content_check CHECK (
    name COLLATE "C" !~ U&'[\0001-\001F\007F-\009F]'
    AND btrim(name, U&'\0020\00A0\1680\2000\2001\2002\2003\2004\2005\2006\2007\2008\2009\200A\2028\2029\202F\205F\3000') <> ''
);
COMMIT;
