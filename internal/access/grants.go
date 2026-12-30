package access

import (
	"sort"
	"strings"
)

// Directory represents one tenant. Email lookup illustrates a demo convention
// for ASCII addresses. A production store must use one canonicalization policy.
type Directory struct {
	ID      string
	Enabled bool
	Users   []Account
}
type Account struct {
	Tenant, Subject, Email string
	Active                 bool
	Memberships            []Membership
}
type Membership struct {
	Tenant, Audience string
	Enabled          bool // reflects both application and membership state
	Roles            map[string][]string
}

// FindAccount is an internal lookup only. An email match grants no access.
func FindAccount(d Directory, email string) (Account, bool) {
	email = strings.TrimSpace(email)
	if d.ID == "" || !d.Enabled || email == "" {
		return Account{}, false
	}
	var match Account
	for _, u := range d.Users {
		if !strings.EqualFold(u.Email, email) {
			continue
		}
		if u.Tenant != d.ID || u.Subject == "" || match.Subject != "" {
			return Account{}, false
		}
		match = u
	}
	return match, match.Subject != ""
}

// Resolve is called only after authentication in the planned service.
// It computes grants for one tenant, active account and application.
func Resolve(d Directory, subject, aud string) (Principal, bool) {
	if !d.Enabled || d.ID == "" || subject == "" || aud == "" {
		return Principal{}, false
	}
	var found *Account
	for i := range d.Users {
		u := &d.Users[i]
		if u.Subject != subject {
			continue
		}
		if u.Tenant != d.ID || !u.Active || found != nil {
			return Principal{}, false
		}
		found = u
	}
	if found == nil {
		return Principal{}, false
	}
	var m *Membership
	for i := range found.Memberships {
		candidate := &found.Memberships[i]
		if candidate.Audience != aud {
			continue
		}
		if candidate.Tenant != d.ID || !candidate.Enabled || m != nil {
			return Principal{}, false
		}
		m = candidate
	}
	if m == nil {
		return Principal{}, false
	}
	set := map[string]bool{}
	for role, grants := range m.Roles {
		if role == "" {
			return Principal{}, false
		}
		for _, g := range grants {
			if g == "" {
				return Principal{}, false
			}
			set[g] = true
		}
	}
	perms := make([]string, 0, len(set))
	for g := range set {
		perms = append(perms, g)
	}
	sort.Strings(perms)
	return Principal{d.ID, subject, aud, perms}, true
}
