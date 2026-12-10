package unreadview_test

import (
	"database/sql"
	"fmt"
	"strings"
	"testing"
	"time"

	"stuntgres/reference/fixture"
)

func TestReferenceAlterTypeUnreadViewCoder336Cycle(t *testing.T) {
	routes(t, coder336Cycle)
}

const (
	coder336UpEnum = `CREATE TYPE new_app_sharing_level AS ENUM (
	'owner',
	'authenticated',
	'organization',
	'public'
)`
	coder336DownEnum = `CREATE TYPE new_app_sharing_level AS ENUM (
	'owner',
	'authenticated',
	'public'
)`
	coder336TemplateColumns = `CREATE VIEW template_with_names AS
	SELECT templates.id,
		templates.created_at,
		templates.updated_at,
		templates.organization_id,
		templates.deleted,
		templates.name,
		templates.provisioner,
		templates.active_version_id,
		templates.description,
		templates.default_ttl,
		templates.created_by,
		templates.icon,
		templates.user_acl,
		templates.group_acl,
		templates.display_name,
		templates.allow_user_cancel_workspace_jobs,
		templates.allow_user_autostart,
		templates.allow_user_autostop,
		templates.failure_ttl,
		templates.time_til_dormant,
		templates.time_til_dormant_autodelete,
		templates.autostop_requirement_days_of_week,
		templates.autostop_requirement_weeks,
		templates.autostart_block_days_of_week,
		templates.require_active_version,
		templates.deprecated,
		templates.activity_bump,
		templates.max_port_sharing_level,
		templates.use_classic_parameter_flow,
`
	coder336NameColumns = `		COALESCE(visible_users.avatar_url, ''::text) AS created_by_avatar_url,
		COALESCE(visible_users.username, ''::text) AS created_by_username,
		COALESCE(visible_users.name, ''::text) AS created_by_name,
		COALESCE(organizations.name, ''::text) AS organization_name,
		COALESCE(organizations.display_name, ''::text) AS organization_display_name,
		COALESCE(organizations.icon, ''::text) AS organization_icon
	FROM ((templates
	  LEFT JOIN visible_users ON ((templates.created_by = visible_users.id)))
	  LEFT JOIN organizations ON ((templates.organization_id = organizations.id)))`
	coder336TemplateView = coder336TemplateColumns + coder336NameColumns
	coder336Comment      = "Joins in the display name information such as username, avatar, and organization name."
	coder336TemplateNote = "COMMENT ON VIEW template_with_names IS '" + coder336Comment + "'"
	coder336SurvivorView = `CREATE VIEW workspaces_expanded AS
	SELECT workspaces.id, templates.name AS template_name, templates.display_name AS template_display_name
	FROM (((workspaces
		JOIN visible_users ON ((workspaces.owner_id = visible_users.id)))
		JOIN organizations ON ((workspaces.organization_id = organizations.id)))
		JOIN templates ON ((workspaces.template_id = templates.id)))`
	coder336SurvivorNote = "COMMENT ON VIEW workspaces_expanded IS '" + coder336Comment + "'"
)

var coder336Up = []string{
	`ALTER TABLE workspace_agent_port_share
	ALTER COLUMN share_level TYPE new_app_sharing_level USING (share_level::text::new_app_sharing_level)`,
	`ALTER TABLE workspace_apps
	ALTER COLUMN sharing_level DROP DEFAULT,
	ALTER COLUMN sharing_level TYPE new_app_sharing_level USING (sharing_level::text::new_app_sharing_level),
	ALTER COLUMN sharing_level SET DEFAULT 'owner'::new_app_sharing_level`,
	`ALTER TABLE templates
	ALTER COLUMN max_port_sharing_level DROP DEFAULT,
	ALTER COLUMN max_port_sharing_level TYPE new_app_sharing_level USING (max_port_sharing_level::text::new_app_sharing_level),
	ALTER COLUMN max_port_sharing_level SET DEFAULT 'owner'::new_app_sharing_level`,
}

var coder336Down = []string{
	`ALTER TABLE workspace_agent_port_share
	ALTER COLUMN share_level TYPE new_app_sharing_level USING (
		CASE
			WHEN share_level = 'organization' THEN 'authenticated'::new_app_sharing_level
			ELSE share_level::text::new_app_sharing_level
		END
	)`,
	`ALTER TABLE workspace_apps
	ALTER COLUMN sharing_level DROP DEFAULT,
	ALTER COLUMN sharing_level TYPE new_app_sharing_level USING (
		CASE
			WHEN sharing_level = 'organization' THEN 'authenticated'::new_app_sharing_level
			ELSE sharing_level::text::new_app_sharing_level
		END
	),
	ALTER COLUMN sharing_level SET DEFAULT 'owner'::new_app_sharing_level`,
	`ALTER TABLE templates
	ALTER COLUMN max_port_sharing_level DROP DEFAULT,
	ALTER COLUMN max_port_sharing_level TYPE new_app_sharing_level USING (
		CASE
			WHEN max_port_sharing_level = 'organization' THEN 'owner'::new_app_sharing_level
			ELSE max_port_sharing_level::text::new_app_sharing_level
		END
	),
	ALTER COLUMN max_port_sharing_level SET DEFAULT 'owner'::new_app_sharing_level`,
}

type coder336DDL func(stage string, queries ...string)

func coder336Transaction(s *scenario, mode string, run func(coder336DDL)) {
	s.t.Helper()
	finish := s.begin(mode)
	var held []*sql.Stmt
	var stage, action, query string
	index := 0
	defer func() {
		if s.t.Failed() {
			s.t.Logf("Coder checkpoint %s: last migration action %s #%d %q", stage, action, index, query)
		}
	}()
	run(func(next string, queries ...string) {
		s.t.Helper()
		if next != stage {
			stage, index = next, 0
		}
		for _, q := range queries {
			index++
			query, action = q, "execute"
			if !s.held {
				s.exec(q, 0)
				continue
			}
			// Prepare when prerequisites exist, retaining each utility handle
			// until this transaction's migration statements are finished.
			action = "prepare"
			stmt := s.prepare(s.e, q)
			held = append(held, stmt)
			action = "execute"
			s.step(fixture.HeldStatement{Executor: s.e, Statement: stmt, SQL: q}, fixture.Exec(q, 0))
		}
	})
	for _, stmt := range held {
		stmt.Close()
	}
	action, query = "commit", ""
	finish(true)
}

func coder336Replace(s *scenario, ddl coder336DDL, stage, enum string, alters []string, old int64) int64 {
	s.t.Helper()
	ddl(stage, "DROP VIEW template_with_names", enum)
	replacement := s.oid("new_app_sharing_level")
	if replacement == old {
		s.t.Fatal("replacement reused sharing type OID", old)
	}
	ddl(stage, alters...)
	ddl(stage, "DROP TYPE app_sharing_level", "ALTER TYPE new_app_sharing_level RENAME TO app_sharing_level",
		coder336TemplateView, coder336TemplateNote)
	return replacement
}

func coder336Boot(s *scenario) {
	s.t.Helper()
	// 060/191 and the 330 views, with unrelated columns and constraints omitted.
	for _, q := range []string{
		`CREATE TYPE app_sharing_level AS ENUM ('owner','authenticated','public')`,
		`CREATE TYPE provisioner_type AS ENUM ('echo','terraform')`,
		`CREATE TABLE templates (
			id uuid, created_at timestamptz, updated_at timestamptz, organization_id uuid,
			deleted boolean, name varchar(64), provisioner provisioner_type, active_version_id uuid,
			description varchar(128), default_ttl bigint, created_by uuid, icon varchar(256),
			user_acl jsonb, group_acl jsonb, display_name varchar(64), allow_user_cancel_workspace_jobs boolean,
			allow_user_autostart boolean, allow_user_autostop boolean, failure_ttl bigint, time_til_dormant bigint,
			time_til_dormant_autodelete bigint, autostop_requirement_days_of_week smallint, autostop_requirement_weeks bigint,
			autostart_block_days_of_week smallint, require_active_version boolean, deprecated text, activity_bump bigint,
			max_port_sharing_level app_sharing_level NOT NULL DEFAULT 'owner'::app_sharing_level,
			use_classic_parameter_flow boolean
		)`,
		`CREATE TABLE workspace_apps (id integer, sharing_level app_sharing_level NOT NULL DEFAULT 'owner'::app_sharing_level)`,
		`CREATE TABLE workspace_agent_port_share (port integer, share_level app_sharing_level NOT NULL)`,
		`CREATE TABLE users (id uuid, username text, name text, avatar_url text)`,
		`CREATE TABLE organizations (id uuid, name text, display_name text, icon text)`,
		`CREATE TABLE workspaces (id uuid, owner_id uuid, organization_id uuid, template_id uuid)`,
		`CREATE VIEW visible_users AS SELECT users.id, users.username, users.name, users.avatar_url FROM users`,
		`COMMENT ON VIEW visible_users IS 'Visible fields of users are allowed to be joined with other tables for including context of other resources.'`,
		coder336TemplateView, coder336TemplateNote, coder336SurvivorView, coder336SurvivorNote,
	} {
		s.exec(q, 0)
	}
	s.exec(fmt.Sprintf("INSERT INTO users VALUES ('%s','alice','Alice','/alice')", coder336UUID(10)), 1)
	s.exec(fmt.Sprintf("INSERT INTO organizations VALUES ('%s','org','Org','/org')", coder336UUID(20)), 1)
	coder336SeedTemplate(s, 1, 20, 10, "t1", "Template 1", "owner")
	coder336SeedTemplate(s, 2, 21, 11, "t2", "Template 2", "authenticated")
	coder336SeedTemplate(s, 3, 20, 10, "t3", "Template 3", "public")
	s.exec("INSERT INTO workspace_apps VALUES (1,'owner'),(2,'authenticated'),(3,'public')", 3)
	s.exec("INSERT INTO workspace_agent_port_share VALUES (1,'owner'),(2,'authenticated'),(3,'public')", 3)
	s.exec(fmt.Sprintf("INSERT INTO workspaces VALUES ('%s','%s','%s','%s'),('%s','%s','%s','%s')",
		coder336UUID(101), coder336UUID(10), coder336UUID(20), coder336UUID(1),
		coder336UUID(103), coder336UUID(10), coder336UUID(20), coder336UUID(3)), 2)
}

func coder336UUID(n int) string {
	return fmt.Sprintf("00000000-0000-0000-0000-%012d", n)
}

func coder336SeedTemplate(s *scenario, id, org, creator int, name, display, label string) {
	s.t.Helper()
	s.exec(fmt.Sprintf(`INSERT INTO templates VALUES (
		'%s','2025-01-02 03:04:05+00','2025-02-03 04:05:06+00','%s',false,'%s','echo','%s',
		'desc',101,'%s','/template','{}','{}','%s',true,false,true,102,103,104,5,105,6,true,'notice',106,'%s',false
	)`, coder336UUID(id), coder336UUID(org), name, coder336UUID(30), coder336UUID(creator), display, label), 1)
}

type coder336ViewID struct{ relation, rule int64 }

func coder336Identity(s *scenario, view string) coder336ViewID {
	s.t.Helper()
	id := coder336ViewID{
		s.scalar("SELECT oid::bigint FROM pg_class WHERE oid='public." + view + "'::regclass"),
		s.scalar("SELECT oid::bigint FROM pg_rewrite WHERE ev_class='public." + view + "'::regclass AND rulename='_RETURN'"),
	}
	if id.relation <= 0 || id.rule <= 0 {
		s.t.Fatal("invalid view/rule identity", view, id)
	}
	return id
}

func coder336Cycle(s *scenario, mode string) {
	s.t.Helper()
	coder336Boot(s)
	three := []string{"owner", "authenticated", "public"}
	four := []string{"owner", "authenticated", "organization", "public"}
	withOrganization := []string{"owner", "authenticated", "public", "organization"}
	mappedTemplate := []string{"owner", "authenticated", "public", "owner"}
	mappedShares := []string{"owner", "authenticated", "public", "authenticated"}
	originalType := s.oid("app_sharing_level")
	template := coder336Identity(s, "template_with_names")
	survivor := coder336Identity(s, "workspaces_expanded")
	coder336Data(s, three, three, three, originalType)

	var upType int64
	coder336Transaction(s, mode, func(ddl coder336DDL) {
		upType = coder336Replace(s, ddl, "initial_up", coder336UpEnum, coder336Up, originalType)
	})
	coder336Committed(s, template, survivor, originalType, upType, 0, three, three, four)
	coder336SeedTemplate(s, 4, 20, 10, "t4", "Template 4", "organization")
	s.exec("INSERT INTO workspace_apps VALUES (4,'organization')", 1)
	s.exec("INSERT INTO workspace_agent_port_share VALUES (4,'organization')", 1)
	coder336Data(s, withOrganization, withOrganization, four, upType)

	coder336Transaction(s, mode, func(ddl coder336DDL) {
		ddl("cors_add_and_view",
			"CREATE TYPE cors_behavior AS ENUM ('simple','passthru')",
			"ALTER TABLE templates ADD COLUMN cors_behavior cors_behavior NOT NULL DEFAULT 'simple'::cors_behavior",
			"DROP VIEW IF EXISTS template_with_names",
			coder336TemplateColumns+"\t\ttemplates.cors_behavior,\n"+coder336NameColumns,
			coder336TemplateNote)
	})
	cors := s.oid("cors_behavior")
	s.run(fixture.Select(`SELECT atttypid::bigint FROM pg_attribute
		WHERE attrelid='public.template_with_names'::regclass AND attname='cors_behavior'`,
		[]string{"atttypid"}, []string{"INT8"}, [][]any{{cors}}))
	warm := coder336TemplateRead(withOrganization)
	var heldTemplate *sql.Stmt
	if s.held {
		heldTemplate = s.prepare(s.conn, warm.Query)
		s.heldRead(heldTemplate, warm)
	}
	s.step(s.conn, warm)

	var downType int64
	coder336Transaction(s, mode, func(ddl coder336DDL) {
		// 354 down first: freeze workspaces_expanded while templates still has
		// both unread enum columns. Leave it untouched through 353 and 336 down.
		before := survivor
		ddl("survivor_recreate", "DROP VIEW workspaces_expanded", coder336SurvivorView, coder336SurvivorNote)
		survivor = coder336Identity(s, "workspaces_expanded")
		if survivor.relation == before.relation || survivor.rule == before.rule {
			s.t.Fatal("354 down did not replace survivor identity", before, survivor)
		}
		coder336SurvivorLinks(s, survivor.rule, upType, cors)
		ddl("cors_column_drop", "DROP VIEW IF EXISTS template_with_names", coder336TemplateView, coder336TemplateNote)
		template = coder336Identity(s, "template_with_names")
		ddl("cors_column_drop", "ALTER TABLE templates DROP COLUMN cors_behavior")
		ddl("cors_type_drop", "DROP TYPE IF EXISTS cors_behavior")
		downType = coder336Replace(s, ddl, "down", coder336DownEnum, coder336Down, upType)
	})
	template = coder336Committed(s, template, survivor, upType, downType, cors, mappedTemplate, mappedShares, three)
	mapped := coder336TemplateRead(mappedTemplate)
	s.step(s.conn, mapped)
	var heldSurvivor *sql.Stmt
	stable := coder336SurvivorRead()
	if heldTemplate != nil {
		s.heldRead(heldTemplate, mapped)
		heldSurvivor = s.prepare(s.conn, stable.Query)
		s.heldRead(heldSurvivor, stable)
	}

	var secondType int64
	coder336Transaction(s, mode, func(ddl coder336DDL) {
		secondType = coder336Replace(s, ddl, "second_up", coder336UpEnum, coder336Up, downType)
	})
	coder336Committed(s, template, survivor, downType, secondType, cors, mappedTemplate, mappedShares, four)
	s.step(s.conn, mapped)
	if heldTemplate != nil {
		s.heldRead(heldTemplate, mapped)
		s.heldRead(heldSurvivor, stable)
	}
}

var coder336Output = []struct {
	name, typ string
	length    int64
}{
	{"id", "UUID", 0},
	{"created_at", "TIMESTAMPTZ", 0},
	{"updated_at", "TIMESTAMPTZ", 0},
	{"organization_id", "UUID", 0},
	{"deleted", "BOOL", 0},
	{"name", "VARCHAR", 64},
	{"provisioner", "provisioner_type", 0},
	{"active_version_id", "UUID", 0},
	{"description", "VARCHAR", 128},
	{"default_ttl", "INT8", 0},
	{"created_by", "UUID", 0},
	{"icon", "VARCHAR", 256},
	{"user_acl", "JSONB", 0},
	{"group_acl", "JSONB", 0},
	{"display_name", "VARCHAR", 64},
	{"allow_user_cancel_workspace_jobs", "BOOL", 0},
	{"allow_user_autostart", "BOOL", 0},
	{"allow_user_autostop", "BOOL", 0},
	{"failure_ttl", "INT8", 0},
	{"time_til_dormant", "INT8", 0},
	{"time_til_dormant_autodelete", "INT8", 0},
	{"autostop_requirement_days_of_week", "INT2", 0},
	{"autostop_requirement_weeks", "INT8", 0},
	{"autostart_block_days_of_week", "INT2", 0},
	{"require_active_version", "BOOL", 0},
	{"deprecated", "TEXT", 0},
	{"activity_bump", "INT8", 0},
	{"max_port_sharing_level", "app_sharing_level", 0},
	{"use_classic_parameter_flow", "BOOL", 0},
	{"created_by_avatar_url", "TEXT", 0},
	{"created_by_username", "TEXT", 0},
	{"created_by_name", "TEXT", 0},
	{"organization_name", "TEXT", 0},
	{"organization_display_name", "TEXT", 0},
	{"organization_icon", "TEXT", 0},
}

// Expected outputs are independent of the SQL corpus, including the absent joins.
func coder336ExpectedTemplates(labels []string) [][]any {
	rows := make([][]any, len(labels))
	for i, label := range labels {
		id, org, creator := i+1, 20, 10
		avatar, user, person, organization, display, icon := "/alice", "alice", "Alice", "org", "Org", "/org"
		if id == 2 {
			org, creator = 21, 11
			avatar, user, person, organization, display, icon = "", "", "", "", "", ""
		}
		rows[i] = []any{
			coder336UUID(id), time.Date(2025, 1, 2, 3, 4, 5, 0, time.UTC), time.Date(2025, 2, 3, 4, 5, 6, 0, time.UTC),
			coder336UUID(org), false, fmt.Sprintf("t%d", id), "echo", coder336UUID(30), "desc", int64(101),
			coder336UUID(creator), "/template", "{}", "{}", fmt.Sprintf("Template %d", id), true, false, true,
			int64(102), int64(103), int64(104), int64(5), int64(105), int64(6), true, "notice", int64(106), label, false,
			avatar, user, person, organization, display, icon,
		}
	}
	return rows
}

func coder336Data(s *scenario, template, shares, enum []string, sharingType int64) {
	s.t.Helper()
	names, types := make([]string, len(coder336Output)), make([]string, len(coder336Output))
	attributes := make([][]any, len(coder336Output))
	provisioner := s.oid("provisioner_type")
	for i, col := range coder336Output {
		names[i], types[i] = col.name, col.typ
		mod := int64(-1)
		if col.length != 0 {
			mod = col.length + 4
		}
		var oid any
		switch col.typ {
		case "provisioner_type":
			types[i], oid = "", provisioner
		case "app_sharing_level":
			types[i], oid = "", sharingType
		}
		attributes[i] = []any{col.name, strings.ToLower(col.typ), mod, oid}
	}
	// A raw enum result must be newly described after the replacement OID changes.
	raw := fixture.Select("SELECT * FROM template_with_names ORDER BY id", names, types, coder336ExpectedTemplates(template))
	raw.Prepared = s.held
	fixture.EnumReferenceRunStep(s.t, s.p.Ctx, s.conn, s.b.Recorder, raw)
	s.run(fixture.Select(`SELECT a.attname, t.typname, a.atttypmod,
		CASE WHEN t.typname IN ('provisioner_type','app_sharing_level') THEN a.atttypid::bigint END AS enum_oid
		FROM pg_attribute a JOIN pg_type t ON t.oid=a.atttypid
		WHERE a.attrelid='public.template_with_names'::regclass AND a.attnum>0 AND NOT a.attisdropped ORDER BY a.attnum`,
		[]string{"attname", "typname", "atttypmod", "enum_oid"}, []string{"NAME", "NAME", "INT4", "INT8"}, attributes))
	coder336Shares(s, s.conn, shares)
	enums := make([][]any, len(enum))
	for i, label := range enum {
		enums[i] = []any{label}
	}
	s.run(fixture.Select(`SELECT enumlabel FROM pg_enum WHERE enumtypid='public.app_sharing_level'::regtype ORDER BY enumsortorder`,
		[]string{"enumlabel"}, []string{"NAME"}, enums))
}

func coder336Shares(s *scenario, conn *sql.Conn, labels []string) {
	s.t.Helper()
	rows := make([][]any, len(labels))
	for i, label := range labels {
		rows[i] = []any{int64(i + 1), label}
	}
	for _, q := range []struct{ table, key, column string }{
		{"workspace_apps", "id", "sharing_level"}, {"workspace_agent_port_share", "port", "share_level"},
	} {
		s.step(conn, fixture.Select("SELECT "+q.key+","+q.column+"::text AS label FROM "+q.table+" ORDER BY "+q.key,
			[]string{q.key, "label"}, []string{"INT4", "TEXT"}, rows))
	}
}

func coder336TemplateRead(labels []string) fixture.Step {
	rows := make([][]any, len(labels))
	for i, label := range labels {
		user, org := "alice", "Org"
		if i == 1 {
			user, org = "", ""
		}
		rows[i] = []any{coder336UUID(i + 1), fmt.Sprintf("t%d", i+1), label, user, org}
	}
	return fixture.Select(`SELECT id, name, max_port_sharing_level::text AS sharing,
		created_by_username, organization_display_name FROM template_with_names ORDER BY id`,
		[]string{"id", "name", "sharing", "created_by_username", "organization_display_name"},
		[]string{"UUID", "VARCHAR", "TEXT", "TEXT", "TEXT"}, rows)
}

func coder336SurvivorRead() fixture.Step {
	return fixture.Select("SELECT * FROM workspaces_expanded ORDER BY id",
		[]string{"id", "template_name", "template_display_name"}, []string{"UUID", "VARCHAR", "VARCHAR"},
		[][]any{{coder336UUID(101), "t1", "Template 1"}, {coder336UUID(103), "t3", "Template 3"}})
}

func coder336Committed(s *scenario, oldView, survivor coder336ViewID, oldType, newType, cors int64, template, shares, enum []string) coder336ViewID {
	s.t.Helper()
	peer := *s
	peer.e = s.peer
	fresh := coder336Identity(s, "template_with_names")
	if fresh.relation == oldView.relation || fresh.rule == oldView.rule || coder336Identity(&peer, "template_with_names") != fresh {
		s.t.Fatal("recreated template view/rule identity was not published", oldView, fresh)
	}
	if got := coder336Identity(s, "workspaces_expanded"); got != survivor {
		s.t.Fatal("survivor view/rule identity changed", survivor, got)
	}
	for _, x := range []*scenario{s, &peer} {
		if got := x.oid("app_sharing_level"); got != newType {
			s.t.Fatal("rename did not publish the replacement OID", got, newType)
		}
		if x.scalar(fmt.Sprintf(`SELECT count(*) FROM pg_type
			WHERE typname='new_app_sharing_level' OR oid::bigint=%d`, oldType)) != 0 {
			s.t.Fatal("temporary type name or retired sharing OID remains", oldType)
		}
		x.run(fixture.Select(`SELECT attname, atttypid::bigint FROM pg_attribute WHERE
			(attrelid='public.templates'::regclass AND attname='max_port_sharing_level') OR
			(attrelid='public.workspace_apps'::regclass AND attname='sharing_level') OR
			(attrelid='public.workspace_agent_port_share'::regclass AND attname='share_level') ORDER BY attname`,
			[]string{"attname", "atttypid"}, []string{"NAME", "INT8"},
			[][]any{{"max_port_sharing_level", newType}, {"share_level", newType}, {"sharing_level", newType}}))
	}
	if cors != 0 {
		if peer.scalar(fmt.Sprintf(`SELECT count(*) FROM pg_type WHERE typname='cors_behavior' OR oid::bigint=%d`, cors)) != 0 ||
			peer.scalar(`SELECT count(*) FROM pg_attribute WHERE attrelid='public.templates'::regclass AND attname='cors_behavior' AND NOT attisdropped`) != 0 {
			s.t.Fatal("CORS type or column survived downgrade", cors)
		}
	}
	coder336Data(s, template, shares, enum, newType)
	s.run(coder336SurvivorRead())
	s.step(s.peer, coder336SurvivorRead())
	s.step(s.peer, coder336TemplateRead(template))
	coder336Shares(s, s.peer, shares)
	coder336SurvivorLinks(s, survivor.rule, newType, cors)
	s.run(fixture.Select(`SELECT obj_description('public.template_with_names'::regclass,'pg_class') AS comment`,
		[]string{"comment"}, []string{"TEXT"}, [][]any{{coder336Comment}}))
	coder336Consumers(s, template)
	coder336Defaults(s)
	return fresh
}

func coder336SurvivorLinks(s *scenario, rule, sharingType, cors int64) {
	s.t.Helper()
	// Source dependencies address the real read attributes, not frozen hidden slots.
	s.run(fixture.Select(fmt.Sprintf(`SELECT DISTINCT a.attname FROM pg_depend d
		JOIN pg_attribute a ON a.attrelid=d.refobjid AND a.attnum=d.refobjsubid
		WHERE d.classid='pg_rewrite'::regclass AND d.objid::bigint=%d
		  AND d.refclassid='pg_class'::regclass AND d.refobjid='public.templates'::regclass ORDER BY a.attname`, rule),
		[]string{"attname"}, []string{"NAME"}, [][]any{{"display_name"}, {"id"}, {"name"}}))
	if s.scalar(fmt.Sprintf(`SELECT count(*) FROM pg_depend
		WHERE classid='pg_rewrite'::regclass AND objid::bigint=%d AND refclassid='pg_type'::regclass
		  AND refobjid::bigint IN (%d,%d)`, rule, sharingType, cors)) != 0 {
		s.t.Fatal("survivor depends on an unread enum type", rule, sharingType, cors)
	}
}

func coder336Consumers(s *scenario, labels []string) {
	s.t.Helper()
	s.exec(`CREATE VIEW coder336_template_consumer AS
		SELECT id, name, created_by_username, organization_display_name FROM template_with_names`, 0)
	nested, joined := make([][]any, len(labels)), make([][]any, len(labels))
	for i, row := range coder336TemplateRead(labels).Rows {
		nested[i] = []any{row[0], row[1], row[3], row[4]}
		joined[i] = []any{row[0], row[3], "alice", "org"}
		if i == 1 {
			joined[i][2], joined[i][3] = nil, nil
		}
	}
	s.run(fixture.Select("SELECT * FROM coder336_template_consumer ORDER BY id",
		[]string{"id", "name", "created_by_username", "organization_display_name"}, []string{"UUID", "VARCHAR", "TEXT", "TEXT"}, nested))
	s.run(fixture.Select(`SELECT t.id, t.created_by_username, u.username AS base_username, o.name AS base_organization
		FROM template_with_names t LEFT JOIN users u ON t.created_by=u.id
		LEFT JOIN organizations o ON t.organization_id=o.id ORDER BY t.id`,
		[]string{"id", "created_by_username", "base_username", "base_organization"}, []string{"UUID", "TEXT", "TEXT", "TEXT"}, joined))
	s.exec("DROP VIEW coder336_template_consumer", 0)
}

func coder336Defaults(s *scenario) {
	s.t.Helper()
	probe := "'" + coder336UUID(99) + "'"
	for _, target := range []struct{ table, key, value, label string }{
		{"templates", "id", probe, "max_port_sharing_level"},
		{"workspace_apps", "id", "99", "sharing_level"},
	} {
		s.exec("INSERT INTO "+target.table+"("+target.key+") VALUES ("+target.value+")", 1)
		where := " WHERE " + target.key + "=" + target.value
		s.run(fixture.Select("SELECT "+target.label+"::text AS label FROM "+target.table+where,
			[]string{"label"}, []string{"TEXT"}, [][]any{{"owner"}}))
		s.exec("DELETE FROM "+target.table+where, 1)
	}
}
