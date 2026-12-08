package fixture

import (
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"strconv"
	"strings"
	"testing"
)

// NodeTreeCorpus is one script of definitions and the released node-tree
// payloads PostgreSQL 18.6 stores for them. Object identities are written as
// labels, so every database can check the same payloads.
type NodeTreeCorpus struct {
	Name       string
	Statements []string
	Want       map[string]string
}

// NodeTreeCorpora reads the corpus. Want was captured from the pinned
// PostgreSQL oracle and never from native output.
func NodeTreeCorpora(t testing.TB) []NodeTreeCorpus {
	t.Helper()
	_, file, _, ok := runtime.Caller(0)
	if !ok {
		t.Fatal("missing corpus location")
	}
	dir := filepath.Join(filepath.Dir(file), "..", "catalogs", "testdata", "node_tree_corpus")
	var out []NodeTreeCorpus
	for _, name := range []string{"arguments", "branches", "builtin", "coercions", "definitions", "families", "literals", "queries"} {
		script, err := os.ReadFile(filepath.Join(dir, name+".sql"))
		if err != nil {
			t.Fatal(err)
		}
		golden, err := os.ReadFile(filepath.Join(dir, name+".tsv"))
		if err != nil {
			t.Fatal(err)
		}
		corpus := NodeTreeCorpus{Name: name, Want: map[string]string{}}
		for statement := range strings.SplitSeq(string(script), ";;\n") {
			if statement != "" {
				corpus.Statements = append(corpus.Statements, statement)
			}
		}
		for line := range strings.SplitSeq(strings.TrimSuffix(string(golden), "\n"), "\n") {
			key, payload, ok := strings.Cut(line, "\t")
			if !ok {
				t.Fatal("malformed corpus line", line)
			}
			corpus.Want[key] = payload
		}
		out = append(out, corpus)
	}
	return out
}

// NodeTreeCorpusNames label the identities of the current database.
var NodeTreeCorpusNames = []string{
	"SELECT oid::text, 'rel:'||relname::text FROM pg_class WHERE oid>=12000",
	"SELECT oid::text, 'typ:'||typname::text FROM pg_type WHERE oid>=12000",
	"SELECT oid::text, 'proc:'||proname::text||'/'||pronargs::text FROM pg_proc WHERE oid>=12000",
	"SELECT oid::text, 'con:'||conname::text FROM pg_constraint WHERE oid>=12000",
	"SELECT oid::text, 'coll:'||collname::text FROM pg_collation WHERE oid>=12000",
	"SELECT oid::text, 'oper:'||oprname::text FROM pg_operator WHERE oid>=12000",
	"SELECT oid::text, 'role:'||rolname::text FROM pg_roles WHERE rolname='postgres' OR oid>=12000",
	"SELECT oid::text, 'enum:'||enumlabel::text FROM pg_enum",
	"SELECT oid::text, 'cfg:'||cfgname::text FROM pg_ts_config WHERE oid>=12000",
	"SELECT oid::text, 'dict:'||dictname::text FROM pg_ts_dict WHERE oid>=12000",
}

// NodeTreeCorpusTrees read every tree the current schema stores, with the key
// of its definition.
var NodeTreeCorpusTrees = []string{
	"SELECT 'rule.act '||c.relname::text||'.'||r.rulename::text, r.ev_action FROM pg_rewrite r JOIN pg_class c ON c.oid=r.ev_class JOIN pg_namespace n ON n.oid=c.relnamespace WHERE n.nspname=current_schema()",
	"SELECT 'rule.qual '||c.relname::text||'.'||r.rulename::text, r.ev_qual FROM pg_rewrite r JOIN pg_class c ON c.oid=r.ev_class JOIN pg_namespace n ON n.oid=c.relnamespace WHERE n.nspname=current_schema()",
	"SELECT 'body '||p.proname::text, p.prosqlbody FROM pg_proc p JOIN pg_namespace n ON n.oid=p.pronamespace WHERE n.nspname=current_schema() AND p.prosqlbody IS NOT NULL",
	"SELECT 'defs '||p.proname::text, p.proargdefaults FROM pg_proc p JOIN pg_namespace n ON n.oid=p.pronamespace WHERE n.nspname=current_schema() AND p.proargdefaults IS NOT NULL",
	"SELECT 'attrdef '||c.relname::text||'.'||d.adnum::text, d.adbin FROM pg_attrdef d JOIN pg_class c ON c.oid=d.adrelid JOIN pg_namespace n ON n.oid=c.relnamespace WHERE n.nspname=current_schema()",
	"SELECT 'con '||k.conname::text, k.conbin FROM pg_constraint k JOIN pg_namespace n ON n.oid=k.connamespace WHERE n.nspname=current_schema() AND k.conbin IS NOT NULL",
	"SELECT 'idx '||CASE WHEN t.relname='lk' THEN 'of lk' ELSE c.relname::text END, i.indexprs FROM pg_index i JOIN pg_class c ON c.oid=i.indexrelid JOIN pg_class t ON t.oid=i.indrelid JOIN pg_namespace n ON n.oid=c.relnamespace WHERE n.nspname=current_schema() AND i.indexprs IS NOT NULL",
	"SELECT 'idxp '||c.relname::text, i.indpred FROM pg_index i JOIN pg_class c ON c.oid=i.indexrelid JOIN pg_namespace n ON n.oid=c.relnamespace WHERE n.nspname=current_schema() AND i.indpred IS NOT NULL",
	"SELECT 'stat '||s.stxname::text, s.stxexprs FROM pg_statistic_ext s JOIN pg_namespace n ON n.oid=s.stxnamespace WHERE n.nspname=current_schema() AND s.stxexprs IS NOT NULL",
	"SELECT 'part '||c.relname::text, p.partexprs FROM pg_partitioned_table p JOIN pg_class c ON c.oid=p.partrelid JOIN pg_namespace n ON n.oid=c.relnamespace WHERE n.nspname=current_schema() AND p.partexprs IS NOT NULL",
	"SELECT 'bound '||c.relname::text, c.relpartbound FROM pg_class c JOIN pg_namespace n ON n.oid=c.relnamespace WHERE n.nspname=current_schema() AND c.relpartbound IS NOT NULL",
	"SELECT 'polq '||p.polname::text, p.polqual FROM pg_policy p JOIN pg_class c ON c.oid=p.polrelid JOIN pg_namespace n ON n.oid=c.relnamespace WHERE n.nspname=current_schema() AND p.polqual IS NOT NULL",
	"SELECT 'polc '||p.polname::text, p.polwithcheck FROM pg_policy p JOIN pg_class c ON c.oid=p.polrelid JOIN pg_namespace n ON n.oid=c.relnamespace WHERE n.nspname=current_schema() AND p.polwithcheck IS NOT NULL",
	"SELECT 'trig '||g.tgname::text, g.tgqual FROM pg_trigger g JOIN pg_class c ON c.oid=g.tgrelid JOIN pg_namespace n ON n.oid=c.relnamespace WHERE n.nspname=current_schema() AND g.tgqual IS NOT NULL",
	"SELECT 'typd '||t.typname::text, t.typdefaultbin FROM pg_type t JOIN pg_namespace n ON n.oid=t.typnamespace WHERE n.nspname=current_schema() AND t.typdefaultbin IS NOT NULL",
}

var (
	nodeTreeCorpusImage = regexp.MustCompile(`(:consttype (\d+|<typ:[^>]*>) :consttypmod -?\d+ :constcollid \d+ :constlen -?\d+ :constbyval false :constisnull false :location -1 :constvalue \d+ \[)([^\]<]*)\]`)
	nodeTreeCorpusOID   = regexp.MustCompile(`[ (](\d{5,})[ )}]`)
	nodeTreeCorpusConst = regexp.MustCompile(`(:consttype (?:<typ:[^>]*>|2205|24|2202|2203|2204|2206|4096|4089|4191|3734|3769) :consttypmod -1 :constcollid 0 :constlen 4 :constbyval true :constisnull false :location -1 :constvalue 4 )\[ (-?\d+) (-?\d+) (-?\d+) (-?\d+) 0 0 0 0 \]`)
)

// NodeTreeCorpusPayload replaces the identities of one database by labels. The
// image of an enum or reg* constant is such an identity too, and the image of an
// array, range or row holds type and relation identities as aligned words: the bytes are
// decoded, so that only the labeled object matches.
func NodeTreeCorpusPayload(payload string, names map[string]string) string {
	var out strings.Builder
	for rest := payload; ; {
		at := nodeTreeCorpusOID.FindStringSubmatchIndex(rest)
		if at == nil {
			out.WriteString(rest)
			break
		}
		oid := rest[at[2]:at[3]]
		out.WriteString(rest[:at[2]])
		if n, err := strconv.ParseUint(oid, 10, 32); err == nil && n >= 12000 && names[oid] != "" {
			oid = "<" + names[oid] + ">"
		}
		out.WriteString(oid)
		rest = rest[at[3]:]
	}
	text := nodeTreeCorpusConst.ReplaceAllStringFunc(out.String(), func(image string) string {
		parts := nodeTreeCorpusConst.FindStringSubmatch(image)
		if _, label := nodeTreeCorpusWord(parts[2:], names); label != "" {
			return parts[1] + "[<" + label + ">]"
		}
		return image
	})
	return nodeTreeCorpusImage.ReplaceAllStringFunc(text, func(image string) string {
		parts := nodeTreeCorpusImage.FindStringSubmatch(image)
		constType := parts[2]
		tokens := strings.Fields(parts[3])
		var words strings.Builder
		for wordIndex := 0; len(tokens) != 0; wordIndex++ {
			n := min(4, len(tokens))
			word := " " + strings.Join(tokens[:n], " ")
			if oid, label := nodeTreeCorpusWord(tokens[:n], names); oid >= 16384 && (strings.HasPrefix(label, "typ:") || strings.HasPrefix(label, "rel:")) {
				word = " <" + label + ">"
			} else if (constType == "1033" || constType == "1034") && strings.HasPrefix(label, "role:") &&
				(constType == "1033" && wordIndex <= 1 || constType == "1034" && wordIndex >= 6 && (wordIndex-6)%4 <= 1) {
				word = " <" + label + ">"
			}
			words.WriteString(word)
			tokens = tokens[n:]
		}
		return parts[1] + words.String() + " ]"
	})
}

// nodeTreeCorpusWord decodes four little-endian image bytes and labels the
// identity they spell.
func nodeTreeCorpusWord(tokens []string, names map[string]string) (uint32, string) {
	if len(tokens) != 4 {
		return 0, ""
	}
	var oid uint32
	for i, token := range tokens {
		n, err := strconv.ParseInt(token, 10, 8)
		if err != nil {
			return 0, ""
		}
		oid |= uint32(uint8(n)) << (8 * i)
	}
	return oid, names[strconv.FormatUint(uint64(oid), 10)]
}

// NodeTreeDeclarations reads the released payload templates of the builtin and
// installed declaration bodies and of the builtin view rewrites, by key. A slot
// between @ signs names an identity that the reader resolves in its own catalog.
func NodeTreeDeclarations(t testing.TB) map[string]string {
	t.Helper()
	_, file, _, ok := runtime.Caller(0)
	if !ok {
		t.Fatal("missing declaration templates")
	}
	data, err := os.ReadFile(filepath.Join(filepath.Dir(file), "..", "catalogs", "testdata", "node_tree_declarations.tsv"))
	if err != nil {
		t.Fatal(err)
	}
	templates := map[string]string{}
	for row := range strings.SplitSeq(strings.TrimSuffix(string(data), "\n"), "\n") {
		key, template, ok := strings.Cut(row, "\t")
		if !ok {
			t.Fatal("malformed declaration template", row)
		}
		templates[key] = template
	}
	return templates
}
