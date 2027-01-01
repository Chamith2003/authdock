// Command demo runs deterministic tenant and authorization decisions on fixtures.
package main

import (
	"fmt"
	"os"

	"github.com/Chamith2003/authdock/internal/access"
)

const mail = "chamith@example.com"

func fixtures() (access.Directory, access.Directory) {
	hotel := access.Directory{ID: "T001", Enabled: true, Users: []access.Account{
		{Tenant: "T001", Subject: "U001", Email: mail, Active: true, Memberships: []access.Membership{
			{Tenant: "T001", Audience: "hotel-api", Enabled: true, Roles: map[string][]string{"manager": {"reservation:cancel:any"}}},
			{Tenant: "T001", Audience: "reports-api", Enabled: true, Roles: map[string][]string{"reader": {"report:read"}}},
		}},
	}}
	uni := access.Directory{ID: "T002", Enabled: true, Users: []access.Account{
		{Tenant: "T002", Subject: "U002", Email: mail, Active: true, Memberships: []access.Membership{
			{Tenant: "T002", Audience: "lms-api", Enabled: true, Roles: map[string][]string{"student": {"course:read"}}},
		}},
	}}
	return hotel, uni
}

type decision struct {
	name         string
	actual, want bool
}

func run() []decision {
	h, u := fixtures()
	a, ha := access.FindAccount(h, mail)
	b, ub := access.FindAccount(u, mail)
	mgr, _ := access.Resolve(h, a.Subject, "hotel-api")
	reader, _ := access.Resolve(h, a.Subject, "reports-api")
	student, _ := access.Resolve(u, b.Subject, "lms-api")
	booking := access.Booking{Tenant: "T001", Owner: "guest", Cancellable: true}
	other := booking
	other.Tenant = "T003"
	_, wrong := access.Resolve(h, b.Subject, "hotel-api")
	h.Users[0].Memberships[0].Enabled = false
	_, membership := access.Resolve(h, a.Subject, "hotel-api")
	_, reports := access.Resolve(h, a.Subject, "reports-api")
	h.Users[0].Active = false
	_, hotelAfter := access.Resolve(h, a.Subject, "reports-api")
	_, uniAfter := access.Resolve(u, b.Subject, "lms-api")
	return []decision{
		{"Same email resolves to separate accounts U001 and U002", ha && ub && a.Subject == "U001" && b.Subject == "U002", true},
		{"University subject resolves in ABC Hotels", wrong, false},
		{"Hotel manager cancels ABC booking", access.CanCancel(mgr, booking), true},
		{"Hotel manager cancels another hotel's booking", access.CanCancel(mgr, other), false},
		{"Reports principal can cancel a hotel booking", access.CanCancel(reader, booking), false},
		{"Reports reader can read a report", access.Allows(reader, "T001", "reports-api", "report:read"), true},
		{"Student can read a course", access.Allows(student, "T002", "lms-api", "course:read"), true},
		{"Student can cancel ABC booking", access.CanCancel(student, booking), false},
		{"Disabled hotel membership resolves", membership, false},
		{"Reports membership still resolves", reports, true},
		{"Suspended hotel account can obtain new reports grants", hotelAfter, false},
		{"University account remains usable", uniAfter, true},
	}
}
func main() {
	fmt.Println("AuthDock / Approach B / synthetic decisions only")
	results := run()
	failures := 0
	for _, d := range results {
		status := "PASS"
		if d.actual != d.want {
			status = "FAIL"
			failures++
		}
		fmt.Printf("%s  %-56s %t\n", status, d.name, d.actual)
	}
	fmt.Printf("%d/%d checks passed\n", len(results)-failures, len(results))
	if failures > 0 {
		os.Exit(1)
	}
}
