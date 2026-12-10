package core

import (
	"fmt"
	"strings"

	"stuntgres/internal/engine/access"
	"stuntgres/internal/engine/authorization"
	"stuntgres/internal/engine/session"
)

type staleLoginError struct{ error }

func (e staleLoginError) Unwrap() error { return e.error }

// ErrStaleLogin distinguishes retirement of the exact login principal from a
// stale reference to some other role encountered while initializing a session.
var ErrStaleLogin error = staleLoginError{authorization.ErrStalePrincipal}

func startupLoginDescriptor(r authorization.Read, principal authorization.PrincipalRef) (authorization.RoleDescriptor, error) {
	d, err := r.Descriptor(principal)
	if err == authorization.ErrStalePrincipal {
		err = ErrStaleLogin
	}
	return d, err
}

// AdmitClientSettings checks a physical client's startup options against one
// committed parameter ACL and role snapshot for its exact admitted identity.
// Trusted providers and persisted defaults do not pass through this boundary.
// The result contains only unregistered dotted names, to be captured as custom
// setting placeholders by the session's default provider.
func (a *DatabaseAdmission) AdmitClientSettings(defaults map[string]string) (map[string]string, error) {
	e := a.Target()
	var authority AuthorizationView
	allowed := func(name string) (bool, error) {
		if authority.inputs == nil {
			e.Mu.Lock()
			catalog := e.Catalog.Current()
			record := e.RoleStore.Published
			roles := e.RoleStore.PublishedRead(&e.Catalog.Owner, catalog)
			e.Mu.Unlock()
			if _, err := startupLoginDescriptor(roles, a.principal); err != nil {
				return false, err
			}
			authority = e.AuthorityView(access.View{
				CatalogOwner: &e.Catalog.Owner, PairedCatalog: catalog, Catalog: catalog,
				RoleRecord: record, Roles: roles, State: authorization.RoleState{CurrentUser: a.principal},
			})
		}
		return parameterSetAuthority(authority, name)
	}
	definitions := e.Settings.Definitions()
	var placeholders map[string]string
	for name, value := range defaults {
		if name == "role" {
			// initialRole consumes this provider value separately and checks the
			// exact login's SET ROLE authority before publishing the session.
			continue
		}
		d, known := definitions[name]
		if !known {
			if !strings.Contains(name, ".") {
				return nil, databaseAdmissionError("42704", fmt.Sprintf(`unrecognized configuration parameter "%s"`, name))
			}
			if placeholders == nil {
				placeholders = make(map[string]string)
			}
			placeholders[name] = value
			continue
		}
		if err := session.StartupSettingAccess(d, allowed); err != nil {
			return nil, err
		}
	}
	return placeholders, nil
}
