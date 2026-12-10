package pgserver

import (
	"bufio"
	"bytes"
	"context"
	"crypto/md5"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"io"
	"net"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestServerClusterCredentialLogs(t *testing.T) {
	const bootstrap, plaintext, changed = "log-bootstrap-fixture", "log-first-plaintext", "log-updated-plaintext"
	const role, malformed, extendedMalformed, referenceOnly = "log_test_user", "secret_unquoted_simple", "secret_unquoted_extended", "secret-reference-only"
	sum := md5.Sum([]byte(changed + role))
	verifier := "md5" + hex.EncodeToString(sum[:])
	hba := []HBARule{{Type: "host", Address: "all", Method: "password"}}
	reference := embeddedStart(t, Config{Listen: "127.0.0.1:0", Cluster: &ClusterConfig{
		HBA: hba, BootstrapPassword: bootstrap, Settings: []string{"standard_conforming_strings=off"},
	}})
	dir := t.TempDir()
	mirror := &embeddedSwitchWriter{}
	server := embeddedStart(t, Config{Listen: "127.0.0.1:0", LogDir: dir, LogWriter: mirror, QueryLog: true, Cluster: &ClusterConfig{
		HBA: hba, BootstrapPassword: bootstrap, Reference: "postgresql://postgres:" + bootstrap + "@" + reference.Addr().String() + "/?sslmode=disable",
	}})
	conn, reader := credentialLogConnect(t, server.Addr(), "postgres", bootstrap)
	query := func(source, state, messagePart string) {
		t.Helper()
		credentialLogSend(t, conn, 'Q', appendString(nil, source))
		credentialLogReady(t, reader, state, messagePart)
	}

	query("/* inspect */ cReAtE UsEr "+role+" WITH PASSWORD E'"+plaintext+"'", "", "")
	credentialLogConnect(t, server.Addr(), role, plaintext)
	// Keep Parse and Execute in different cycles, so the latter must protect
	// the retained statement source rather than relying on the Parse step.
	statement := "credential_step"
	parse := func(source string) {
		t.Helper()
		body := appendString(appendString(nil, statement), source)
		credentialLogSend(t, conn, 'P', appendInt16(body, 0))
		credentialLogSend(t, conn, 'S', nil)
	}
	execute := func(state, messagePart string) {
		t.Helper()
		bind := appendString(appendString(nil, ""), statement)
		credentialLogSend(t, conn, 'B', append(bind, make([]byte, 6)...))
		credentialLogSend(t, conn, 'E', appendInt32(appendString(nil, ""), 0))
		credentialLogSend(t, conn, 'S', nil)
		credentialLogReady(t, reader, state, messagePart)
	}
	parse("ALTER ROLE " + role + " ENCRYPTED PASSWORD '" + verifier + "'")
	credentialLogReady(t, reader, "", "")
	execute("", "")
	credentialLogConnect(t, server.Addr(), role, changed)
	credentialLogConnect(t, reference.Addr(), role, changed) // The reference executed the original verifier.
	credentialLogSend(t, conn, 'C', appendString([]byte{'S'}, statement))
	credentialLogSend(t, conn, 'S', nil)
	credentialLogReady(t, reader, "", "")
	parse("ALTER USER missing_log_role PASSWORD '" + plaintext + "'")
	credentialLogReady(t, reader, "", "")
	execute("42704", "missing_log_role")
	credentialLogSend(t, conn, 'C', appendString([]byte{'S'}, statement))
	credentialLogSend(t, conn, 'S', nil)
	credentialLogReady(t, reader, "", "")
	parse("ALTER USER " + role + " PASSWORD " + extendedMalformed)
	credentialLogReady(t, reader, "42601", extendedMalformed)

	query("CREATE GROUP malformed_group PASSWORD "+malformed, "42601", malformed)
	// Standard strings accept a password ending in a backslash here. The
	// reference's nonstandard scanner instead quotes it in a lexical error.
	query("CREATE ROLE mirrored_lexeme PASSWORD '"+referenceOnly+`\'`, "", "")
	const mixedSecret = "secret-mixed-dollar"
	const mixedVisible = "SELECT 'after_role_sql' AS readable"
	query("CREATE GROUP dollar_group PASSWORD $pw$"+mixedSecret+"; '$pw$; "+mixedVisible, "", "")
	const ordinary = "SELECT 'ordinary-password-marker' AS readable"
	query(ordinary, "", "")
	query("SELECT ordinary_missing_field", "42703", "ordinary_missing_field")
	const suffixSecret = "later-role-password-fixture"
	query(`ALTER ROLE postgres SET "" TO 'ordinary'; CREATE ROLE later_role PASSWORD '`+suffixSecret+`'`, "42601", "zero-length")
	const replaceSecret = "malformed-replace-role-password-fixture"
	const replace = "CREATE OR /* syntax is still invalid */ REPLACE ROLE rejected_replace PASSWORD '" + replaceSecret + "'"
	query(replace, "42601", "ROLE")
	parse(replace)
	credentialLogReady(t, reader, "42601", "ROLE")
	const falseAtomicSecret = "malformed-begin-role-password-fixture"
	const falseAtomic = "CREATE ROLE begin atomic PASSWORD '" + falseAtomicSecret + "'"
	query(falseAtomic, "42601", "")
	parse(falseAtomic)
	credentialLogReady(t, reader, "42601", "")
	const inlineSecret = "inline-role-password-fixture"
	query("CREATE PROCEDURE inline_credential() BEGIN ATOMIC CREATE ROLE inline_user PASSWORD '"+inlineSecret+"'; END @", "42601", "")
	const invalidSQL = "ALTER ROLE postgres PASSWORD '\xff'"
	query(invalidSQL, "22021", "0xff")
	parse(invalidSQL)
	credentialLogReady(t, reader, "22021", "0xff")
	const mixedError = "missing_after_credential"
	query("CREATE ROLE before_missing PASSWORD '"+mixedSecret+"'; SELECT "+mixedError, "42703", mixedError)
	query("CREATE TABLE credential_rule_src(v int); CREATE TABLE credential_rule_sink(v int)", "", "")
	const ruleError = "missing_after_credential_rule"
	query("CREATE RULE credential_rule AS ON INSERT TO credential_rule_src DO (INSERT INTO credential_rule_sink VALUES (NEW.v); SELECT NEW.v); "+
		"CREATE ROLE before_rule_missing PASSWORD '"+mixedSecret+"'; SELECT "+ruleError, "42703", ruleError)
	const routineError = "missing_after_credential_routine"
	query("CREATE OR REPLACE FUNCTION credential_log_atomic() RETURNS integer LANGUAGE SQL BEGIN ATOMIC SELECT 1 AS end; END; "+
		"CREATE ROLE before_routine_missing PASSWORD '"+mixedSecret+"'; SELECT "+routineError, "42703", routineError)
	const quoted = `CREATE ROLE quoted_member IN ROLE "password", "readers"`
	query(quoted, "42704", "password")
	const rename = "ALTER ROLE missing_log_rename_source RENAME TO password"
	query(rename, "42704", "missing_log_rename_source")
	const unicode = "SELECT unicode_missing, 'create password café'"
	query(unicode, "42703", "unicode_missing")
	const unicodeParse = "SELECT 'create password café' +"
	for _, step := range []struct{ name, source string }{
		{"ordinary_pipeline_first", "SELECT 4"},
		{"ordinary_pipeline_second", unicodeParse},
	} {
		body := appendString(appendString(nil, step.name), step.source)
		credentialLogSend(t, conn, 'P', appendInt16(body, 0))
	}
	credentialLogSend(t, conn, 'S', nil)
	credentialLogReady(t, reader, "42601", "syntax error at end of input")
	ctx, cancel := context.WithTimeout(context.Background(), testLiveness)
	defer cancel()
	if err := server.Shutdown(ctx); err != nil {
		t.Fatal(err)
	}

	secrets := []string{bootstrap, plaintext, changed, verifier, malformed, extendedMalformed, referenceOnly, mixedSecret, suffixSecret, replaceSecret, falseAtomicSecret, inlineSecret, "0xff"}
	checkSecret := func(location, text string) {
		t.Helper()
		for _, secret := range secrets {
			if strings.Contains(text, secret) {
				t.Fatalf("credential leaked into %s", location)
			}
		}
	}
	readLog := func(name string) []byte {
		t.Helper()
		data, err := os.ReadFile(filepath.Join(dir, name))
		if err != nil {
			t.Fatal(err)
		}
		checkSecret(name, string(data))
		return data
	}
	readLog("server.log")
	checkSecret("mirrored operational/SQL log", mirror.text())
	errors := string(readLog("error.log"))
	if !strings.Contains(errors, redactedCredentialDiagnostic) || !strings.Contains(errors, `"error":"42601"`) || !strings.Contains(errors, `column \"ordinary_missing_field\" does not exist`) {
		t.Fatal("SQL log lost protected or ordinary diagnostics")
	}
	if !strings.Contains(errors, `column \"`+mixedError+`\" does not exist`) || !strings.Contains(errors, `role \"password\" does not exist`) ||
		!strings.Contains(errors, `column \"`+ruleError+`\" does not exist`) || !strings.Contains(errors, `column \"`+routineError+`\" does not exist`) ||
		!strings.Contains(errors, `role \"missing_log_rename_source\" does not exist`) {
		t.Fatal("SQL log replaced an unrelated diagnostic")
	}
	decoder := json.NewDecoder(bytes.NewReader(readLog("query.log")))
	var sawCreate, sawExecute, sawOrdinary, sawMixed, sawReferenceError, sawReferenceExecuteError bool
	var mixedNative, mixedReference, quotedOrdinary, unicodeReference bool
	var ruleNative, ruleReference, renameOrdinary, pipelineOrdinary bool
	var routineNative, routineReference bool
	for {
		var record struct {
			Query    string      `json:"query"`
			Frontend string      `json:"frontend"`
			ErrorRef string      `json:"error_ref"`
			Steps    []queryStep `json:"steps"`
			Diff     []string    `json:"response_diff"`
			Response []struct {
				Type string `json:"type"`
				Data []byte `json:"data"`
			} `json:"response"`
			ResponseRef []struct {
				Type string `json:"type"`
				Data []byte `json:"data"`
			} `json:"response_ref"`
		}
		if err := decoder.Decode(&record); err != nil {
			if err == io.EOF {
				break
			}
			t.Fatal(err)
		}
		var batchError, firstCompletion string
		switch {
		case strings.Contains(record.Query, ruleError):
			batchError, firstCompletion = ruleError, "CREATE RULE"
		case strings.Contains(record.Query, routineError):
			batchError, firstCompletion = routineError, "CREATE FUNCTION"
		}
		var batchCompletions []string
		for _, frame := range record.Response {
			checkSecret("native raw query-log response", string(frame.Data))
			if frame.Type == "C" && strings.Contains(record.Query, "UsEr "+role) && string(trimCString(frame.Data)) == "CREATE ROLE" {
				sawCreate = true
			}
			if frame.Type == "C" && record.Frontend == "BES" && strings.Contains(record.Query, "ALTER ROLE "+role) && string(trimCString(frame.Data)) == "ALTER ROLE" {
				sawExecute = len(record.Steps) == 3 && strings.Contains(record.Steps[1].Query, "[REDACTED]")
			}
			if frame.Type == "D" && record.Query == ordinary && strings.Contains(string(frame.Data), "ordinary-password-marker") {
				sawOrdinary = true
			}
			if frame.Type == "D" && strings.Contains(record.Query, mixedVisible) && strings.Contains(string(frame.Data), "after_role_sql") {
				sawMixed = true
			}
			if frame.Type == "E" && strings.Contains(record.Query, mixedError) {
				mixedNative = strings.Contains(errorFields(frame.Data)["message"], mixedError)
			}
			if frame.Type == "E" && record.Query == quoted {
				quotedOrdinary = strings.Contains(errorFields(frame.Data)["message"], `role "password"`)
			}
			if batchError != "" {
				if frame.Type == "C" {
					batchCompletions = append(batchCompletions, string(trimCString(frame.Data)))
				}
				if frame.Type == "E" {
					got := strings.Join(batchCompletions, ",") == firstCompletion+",CREATE ROLE" &&
						strings.Contains(errorFields(frame.Data)["message"], batchError)
					if batchError == ruleError {
						ruleNative = got
					} else {
						routineNative = got
					}
				}
			}
		}
		for _, frame := range record.ResponseRef {
			checkSecret("reference raw query-log response", string(frame.Data))
			if frame.Type == "E" && record.ErrorRef == "42601" && strings.Contains(record.Query, "mirrored_lexeme") {
				fields := errorFields(frame.Data)
				sawReferenceError = fields["message"] == redactedCredentialDiagnostic && strings.Contains(strings.Join(record.Diff, "\n"), "reference only")
			}
			if frame.Type == "E" && record.ErrorRef == "42704" && record.Frontend == "BES" && strings.Contains(record.Query, "missing_log_role") {
				sawReferenceExecuteError = errorFields(frame.Data)["message"] == redactedCredentialDiagnostic
			}
			if frame.Type == "E" && strings.Contains(record.Query, mixedError) {
				mixedReference = strings.Contains(errorFields(frame.Data)["message"], mixedError) && len(record.Diff) == 0
			}
			if frame.Type == "E" && record.Query == unicode {
				unicodeReference = strings.Contains(errorFields(frame.Data)["message"], "unicode_missing") && len(record.Diff) == 0
			}
			if frame.Type == "E" && batchError != "" {
				got := strings.Contains(errorFields(frame.Data)["message"], batchError) && len(record.Diff) == 0
				if batchError == ruleError {
					ruleReference = got
				} else {
					routineReference = got
				}
			}
			if frame.Type == "E" && record.Query == rename {
				renameOrdinary = strings.Contains(errorFields(frame.Data)["message"], "missing_log_rename_source") && len(record.Diff) == 0
			}
			if frame.Type == "E" && record.Frontend == "PPS" && len(record.Steps) == 3 && record.Steps[1].Query == unicodeParse {
				pipelineOrdinary = errorFields(frame.Data)["message"] == "syntax error at end of input" && len(record.Diff) == 0
			}
		}
	}
	if !sawCreate || !sawExecute || !sawOrdinary || !sawMixed || !sawReferenceError || !sawReferenceExecuteError {
		t.Fatalf("missing log evidence: create=%t execute=%t ordinary=%t mixed=%t reference error/diff=%t reference execute error=%t", sawCreate, sawExecute, sawOrdinary, sawMixed, sawReferenceError, sawReferenceExecuteError)
	}
	if !mixedNative || !mixedReference || !quotedOrdinary || !unicodeReference {
		t.Fatalf("ordinary diagnostics lost: mixed native=%t mixed reference=%t quoted=%t non-ASCII reference=%t", mixedNative, mixedReference, quotedOrdinary, unicodeReference)
	}
	if !ruleNative || !ruleReference || !renameOrdinary || !pipelineOrdinary {
		t.Fatalf("ordinary diagnostics lost: rule native=%t rule reference=%t rename=%t Parse-only reference=%t", ruleNative, ruleReference, renameOrdinary, pipelineOrdinary)
	}
	if !routineNative || !routineReference {
		t.Fatalf("END alias disrupted statement attribution: routine native=%t routine reference=%t", routineNative, routineReference)
	}
}

func TestServerClusterCredentialErrorsWithoutQueryLog(t *testing.T) {
	const secret = "malformed-standalone-log-fixture"
	mirror := &embeddedSwitchWriter{}
	server := embeddedStart(t, Config{Listen: "127.0.0.1:0", LogWriter: mirror, Cluster: &ClusterConfig{
		HBA: []HBARule{{Type: "host", Address: "all", Method: "trust"}},
	}})
	conn, reader := clusterDial(t, server.Addr())
	clusterStartupPacket(t, conn, "user", "postgres", "database", "postgres")
	expectClusterAuthOK(t, reader)
	clusterReadReady(t, reader)
	credentialLogSend(t, conn, 'Q', appendString(nil, "ALTER ROLE postgres PASSWORD '"+secret))
	credentialLogReady(t, reader, "42601", secret)
	credentialLogSend(t, conn, 'Q', appendString(nil, "ALTER ROLE postgres PASSWORD '\xff'"))
	credentialLogReady(t, reader, "22021", "0xff")
	text := mirror.text()
	if strings.Contains(text, secret) || strings.Contains(text, "0xff") || !strings.Contains(text, redactedCredentialDiagnostic) ||
		!strings.Contains(text, `"error":"42601"`) || !strings.Contains(text, `"error":"22021"`) {
		t.Fatal("SQL error log did not protect malformed role credential independently of query logging")
	}
}

func TestServerClusterCredentialLogsWithUnavailableReference(t *testing.T) {
	hba := []HBARule{{Type: "host", Address: "all", Method: "trust"}}
	ref := embeddedStart(t, Config{Listen: "127.0.0.1:0", Cluster: &ClusterConfig{HBA: hba}})
	log := &embeddedSwitchWriter{}
	server := embeddedStart(t, Config{Listen: "127.0.0.1:0", QueryLog: true, QueryLogWriter: log, Cluster: &ClusterConfig{
		HBA: hba, Reference: "postgresql://missing_reference_login@" + ref.Addr().String() + "/?sslmode=disable",
	}})
	conn, reader := clusterDial(t, server.Addr())
	clusterStartupPacket(t, conn, "user", "postgres", "database", "postgres")
	expectClusterAuthOK(t, reader)
	clusterReadReady(t, reader)
	const ordinary = "SELECT 71 AS available_native"
	for _, query := range []string{"CREATE ROLE unavailable_mirror PASSWORD 'private-log-fixture'", ordinary} {
		credentialLogSend(t, conn, 'Q', appendString(nil, query))
		credentialLogReady(t, reader, "", "")
	}
	ctx, cancel := context.WithTimeout(context.Background(), testLiveness)
	defer cancel()
	if err := server.Shutdown(ctx); err != nil {
		t.Fatal(err)
	}
	var checked int
	decoder := json.NewDecoder(strings.NewReader(log.text()))
	for {
		var record struct {
			Query     string         `json:"query"`
			ErrorRef  string         `json:"error_ref"`
			Reference []queryMessage `json:"response_ref"`
		}
		if err := decoder.Decode(&record); err != nil {
			if err == io.EOF {
				break
			}
			t.Fatal(err)
		}
		if record.Query != ordinary && !strings.Contains(record.Query, "unavailable_mirror") {
			continue
		}
		if record.ErrorRef != "08001" || len(record.Reference) == 0 {
			t.Fatal("missing synthesized reference login failure")
		}
		fields, _ := record.Reference[len(record.Reference)-1].Decoded.(map[string]any)
		message, _ := fields["message"].(string)
		if !strings.Contains(message, `role "missing_reference_login" does not exist`) {
			t.Fatal("lost the cause of the synthesized reference login failure")
		}
		checked++
	}
	if checked != 2 {
		t.Fatalf("expected login diagnostics on the sensitive and ordinary cycles, got %d", checked)
	}
}

func credentialLogConnect(t *testing.T, address net.Addr, user, password string) (net.Conn, *bufio.Reader) {
	t.Helper()
	conn, reader := clusterDial(t, address)
	clusterStartupPacket(t, conn, "user", user, "database", "postgres")
	tag, body := nextClusterFrame(t, reader)
	if tag != 'R' || len(body) != 4 || binary.BigEndian.Uint32(body) != 3 {
		t.Fatalf("expected a cleartext password challenge, got %c", tag)
	}
	credentialLogSend(t, conn, 'p', appendString(nil, password))
	expectClusterAuthOK(t, reader)
	clusterReadReady(t, reader)
	return conn, reader
}

func credentialLogSend(t *testing.T, conn net.Conn, tag byte, body []byte) {
	t.Helper()
	if _, err := conn.Write(append(appendInt32([]byte{tag}, uint32(4+len(body))), body...)); err != nil {
		t.Fatal(err)
	}
}

func credentialLogReady(t *testing.T, reader *bufio.Reader, state, messagePart string) {
	t.Helper()
	for {
		tag, body := nextClusterFrame(t, reader)
		switch tag {
		case 'E':
			fields := errorFields(body)
			if state == "" || fields["code"] != state || !strings.Contains(fields["message"], messagePart) {
				t.Fatalf("unexpected client diagnostic SQLSTATE %s, expected %s and intact message=%t", fields["code"], state, strings.Contains(fields["message"], messagePart))
			}
			state = ""
		case 'Z':
			if state != "" {
				t.Fatalf("no client diagnostic for expected SQLSTATE %s", state)
			}
			return
		}
	}
}
