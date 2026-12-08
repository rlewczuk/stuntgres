CREATE TYPE en AS ENUM('a','b');;
CREATE DOMAIN dtx AS text;;
CREATE DOMAIN dint AS integer;;
CREATE DOMAIN dvc AS varchar(7);;
CREATE DOMAIN dnum AS numeric(5,2);;
CREATE TABLE a(i integer, i2 smallint, i8 bigint, f4 real, f8 double precision, n numeric(6,2), t text, v varchar(5), c char(3), nm name, dt dtx, di dint, dv dvc, dn dnum, d date, ts timestamp, tz timestamptz, tm time, iv interval, ba bytea, bi bit(8), vb varbit, uu uuid, o oid, rc regclass, jb jsonb, js json, ar integer[], tar text[], var varchar(4)[], b boolean, ch "char", m money, en en, tx integer, xi xid, ct tid, ip inet, ci cidr, ma macaddr, pt point, bx box, lsn pg_lsn);;
CREATE VIEW e248 AS SELECT tar||v AS r248, tar||c AS x, c||tar AS y, array_append(tar,v) AS z, array_prepend(c,tar) AS q, var||v AS w FROM a;;
CREATE VIEW e250 AS SELECT make_interval(hours=>1, years=>2) x, make_interval(secs=>5) y, make_interval(1, days=>2) z, make_date(day=>1,month=>2,year=>3) d, make_timestamptz(2020,1,2,3,4,5,timezone=>'UTC') e;;
CREATE VIEW e251 AS SELECT query_to_xml(tableforest=>false, query=>'select 1', nulls=>true, targetns=>'') x;;
