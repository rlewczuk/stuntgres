package pgserver

import (
	"context"

	"stuntgres/internal/parser"
	"stuntgres/internal/pgsession"
	"stuntgres/internal/sqltype"
)

// Reference statement and portal names have their own lifetime: a Parse or
// Bind can succeed on just one backend, even in a cycle the native side skips.
// Track only whether a name can disclose a credential, never its original SQL
// or parameter values. For a simple batch, each CommandComplete advances the
// source ordinal; an extended pipeline without such attribution is conservative.
type referenceCredentials struct {
	settings                          referenceLexSettings
	simple                            parser.RolePasswordLog
	statements, portals               map[string]bool
	pendingStatements, pendingPortals map[string]bool // possible additions until acknowledgments
	changes                           []referenceCredentialChange
	counts                            [3]int // Parse, Bind and Close ordinals in this cycle
	sensitive, invalidateUnnamed      bool
	mayHaveExecuted                   bool // settings can change only after SQL execution
	partial                           bool // a sensitive cycle lost its reference boundary
}

type referenceLexSettings struct {
	encoding, stringMode string
}

func (s *referenceLexSettings) parameter(decoded any) {
	fields, _ := decoded.(map[string]any)
	value, _ := fields["value"].(string)
	switch fields["name"] {
	case "client_encoding":
		s.encoding = value
	case "standard_conforming_strings":
		s.stringMode = value
	}
}

// profile classifies the mirror's SQL using its own reported lexical settings.
// Only a candidate with undecodable or unknown multibyte input is ambiguous.
func (s referenceLexSettings) profile(source []byte) (log parser.RolePasswordLog, ambiguous bool) {
	if !parser.RawRolePasswordCandidate(source) {
		return log, false
	}
	text := string(source)
	for _, b := range source {
		if b >= 128 {
			if s.encoding == "" {
				return log, true
			}
			decoded, err := sqltype.ConvertBinaryEncoding(context.Background(), text, s.encoding, "UTF8")
			if err != nil {
				return log, true
			}
			text = decoded
			break
		}
	}
	log = parser.ProjectRolePasswords(text, s.stringMode)
	log.SQL = "" // the mirror needs only statement attribution
	return log, false
}

type referenceCredentialChange struct {
	name              string
	kind, ordinal     int
	portal, sensitive bool
}

// Names with non-ASCII bytes could be spelled in a different client encoding
// on a later frame. Group these names conservatively rather than retaining a
// second copy of the session's text codec or guessing their identity.
const otherCredentialName = "\x00"

func credentialName(name string) string {
	for i := range len(name) {
		if name[i] >= 128 {
			return otherCredentialName
		}
	}
	return name
}

func (r *referenceCredentials) observe(m frontendMessage, first bool) {
	if r == nil {
		return
	}
	body := m.Body
	const parse, bind, close = 0, 1, 2
	settings := r.settings
	if r.mayHaveExecuted || r.partial {
		settings = referenceLexSettings{}
	}
	switch m.Tag {
	case 'Q', 'E', 'F':
		// Pre-execution messages (including Parse) cannot change encoding
		// or string mode. Execute, Query and FunctionCall may change either
		// before we consume the mirror's ParameterStatus at the boundary.
		r.mayHaveExecuted = true
	}
	switch m.Tag {
	case 'Q':
		source := trimCString(body)
		profile, ambiguous := settings.profile(source)
		r.sensitive = r.sensitive || ambiguous
		if first {
			r.simple = profile
		} else {
			r.sensitive = r.sensitive || r.simple.Sensitive(-1) || profile.Sensitive(-1)
			r.simple = parser.RolePasswordLog{}
		}
		// A complete simple Query at the start of the reference cycle
		// invalidates the unnamed statement even when its SQL is rejected.
		if first && len(source)+1 == len(body) {
			r.invalidateUnnamed = true
		}
	case 'P':
		r.counts[parse]++
		rawName := trimCString(body)
		if len(rawName) == len(body) {
			return
		}
		profile, ambiguous := settings.profile(trimCString(body[len(rawName)+1:]))
		sensitive := ambiguous || profile.Sensitive(-1)
		r.sensitive = r.sensitive || sensitive
		if sensitive || len(r.statements)+len(r.pendingStatements) != 0 {
			r.stage(parse, false, credentialName(string(rawName)), sensitive)
		}
	case 'B':
		r.counts[bind]++
		if len(r.statements)+len(r.pendingStatements)+len(r.portals)+len(r.pendingPortals) == 0 {
			return
		}
		portal, err := pgsession.ConsumeString(&body)
		if err != nil {
			return
		}
		statement, err := pgsession.ConsumeString(&body)
		if err != nil {
			return
		}
		statement = credentialName(statement)
		sensitive := r.statements[statement] || r.pendingStatements[statement]
		r.sensitive = r.sensitive || sensitive
		r.stage(bind, true, credentialName(portal), sensitive)
	case 'D', 'E', 'C':
		if m.Tag == 'C' {
			r.counts[close]++
		}
		if len(r.statements)+len(r.pendingStatements)+len(r.portals)+len(r.pendingPortals) == 0 || len(body) == 0 {
			return
		}
		portal := m.Tag == 'E' || body[0] == 'P'
		if m.Tag != 'E' {
			body = body[1:]
		}
		name, err := pgsession.ConsumeString(&body)
		if err != nil {
			return
		}
		name = credentialName(name)
		if portal {
			r.sensitive = r.sensitive || r.portals[name] || r.pendingPortals[name]
		} else {
			r.sensitive = r.sensitive || r.statements[name] || r.pendingStatements[name]
		}
		if m.Tag == 'C' {
			r.stage(close, portal, name, false)
		}
	}
}

func (r *referenceCredentials) stage(kind int, portal bool, name string, sensitive bool) {
	state, pending := &r.statements, &r.pendingStatements
	if portal {
		state, pending = &r.portals, &r.pendingPortals
	}
	if sensitive {
		if *pending == nil {
			*pending = make(map[string]bool)
		}
		(*pending)[name] = true
	} else if name == otherCredentialName || !(*state)[name] && !(*pending)[name] {
		return
	}
	r.changes = append(r.changes, referenceCredentialChange{name, kind, r.counts[kind], portal, sensitive})
}

func (r *referenceCredentials) finish(response []queryMessage, cycle bool) {
	if r == nil {
		return
	}
	var completed [3]int
	var ready, idle bool
	ordinal := -1 // before a completion, a diagnostic may concern the full script
	for i := range response {
		m := &response[i]
		if !m.synthetic && (r.partial || cycle && (r.sensitive || r.simple.Sensitive(ordinal))) {
			redactCredentialDiagnostic(m)
		}
		if !cycle {
			continue
		}
		switch m.Type {
		case "C":
			ordinal = max(ordinal+1, 1)
		case "S":
			r.settings.parameter(m.Decoded)
		case "1":
			completed[0]++
		case "2":
			completed[1]++
		case "3":
			completed[2]++
		case "Z":
			ready = true
			fields, _ := m.Decoded.(map[string]any)
			idle = fields["status"] == "I"
		}
	}
	if !cycle {
		return
	}
	if r.invalidateUnnamed && ready {
		delete(r.statements, "")
	}
	for _, change := range r.changes {
		if change.ordinal > completed[change.kind] {
			continue
		}
		state := &r.statements
		if change.portal {
			state = &r.portals
		}
		if change.sensitive {
			if *state == nil {
				*state = make(map[string]bool)
			}
			(*state)[change.name] = true
		} else {
			delete(*state, change.name)
		}
	}
	if idle {
		clear(r.portals)
	}
	r.partial = !ready && (r.partial || r.sensitive || r.simple.Sensitive(-1))
	r.simple = parser.RolePasswordLog{}
	r.sensitive, r.invalidateUnnamed = false, false
	r.mayHaveExecuted = false
	r.changes, r.counts = nil, [3]int{}
	clear(r.pendingStatements)
	clear(r.pendingPortals)
}
