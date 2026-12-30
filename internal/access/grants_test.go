package access

import (
	"reflect"
	"testing"
)

func sample() Directory {
	return Directory{"T1", true, []Account{{"T1", "A", "chamith@example.com", true, []Membership{
		{"T1", "hotel-api", true, map[string][]string{"staff": {"z", "a"}, "reader": {"a"}}},
		{"T1", "expenses", true, nil},
	}}}}
}
func TestLookup(t *testing.T) {
	d := sample()
	a, ok := FindAccount(d, " CHAMITH@example.com ")
	if !ok || a.Subject != "A" {
		t.Fatal("email lookup")
	}
	if _, ok := FindAccount(d, "absent@example.com"); ok {
		t.Fatal("unknown email")
	}
	d.Users = append(d.Users, a)
	if _, ok := FindAccount(d, a.Email); ok {
		t.Fatal("ambiguous email")
	}
	d.Enabled = false
	if _, ok := FindAccount(d, a.Email); ok {
		t.Fatal("disabled directory")
	}
}
func TestResolve(t *testing.T) {
	d := sample()
	p, ok := Resolve(d, "A", "hotel-api")
	if !ok || !reflect.DeepEqual(p, Principal{"T1", "A", "hotel-api", []string{"a", "z"}}) {
		t.Fatalf("unexpected %+v", p)
	}
	q, ok := Resolve(d, "A", "expenses")
	if !ok || len(q.Permissions) > 0 {
		t.Fatal("no role should grant nothing")
	}
	for _, ids := range [][2]string{{"", "hotel-api"}, {"A", ""}, {"A", "lms-api"}, {"B", "hotel-api"}} {
		if _, ok := Resolve(d, ids[0], ids[1]); ok {
			t.Fatal(ids)
		}
	}
}
func TestInactiveOrInconsistentData(t *testing.T) {
	for name, edit := range map[string]func(*Directory){
		"tenant":               func(d *Directory) { d.Enabled = false },
		"missing tenant":       func(d *Directory) { d.ID = "" },
		"account":              func(d *Directory) { d.Users[0].Active = false },
		"wrong directory":      func(d *Directory) { d.Users[0].Tenant = "T9" },
		"ambiguous subject":    func(d *Directory) { d.Users = append(d.Users, d.Users[0]) },
		"membership":           func(d *Directory) { d.Users[0].Memberships[0].Enabled = false },
		"wrong tenant":         func(d *Directory) { d.Users[0].Memberships[0].Tenant = "T9" },
		"ambiguous membership": func(d *Directory) { m := d.Users[0].Memberships; d.Users[0].Memberships = append(m, m[0]) },
		"empty role":           func(d *Directory) { d.Users[0].Memberships[0].Roles[""] = nil },
		"empty grant":          func(d *Directory) { d.Users[0].Memberships[0].Roles["staff"] = []string{""} },
	} {
		t.Run(name, func(t *testing.T) {
			d := sample()
			edit(&d)
			if _, ok := Resolve(d, "A", "hotel-api"); ok {
				t.Fatal("granted")
			}
		})
	}
}
