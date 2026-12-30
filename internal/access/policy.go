// Package access evaluates trusted local data in the AuthDock Approach B demo.
// No method verifies tokens, consumes client input or authenticates users.
package access

// Principal is a projection of validated data under one trusted issuer.
type Principal struct {
	Tenant, Subject, Audience string
	Permissions               []string
}

// Allows compares the verified context to the service's trusted target.
// targetTenant must come from a protected resource or verified route context.
func Allows(p Principal, targetTenant, api, perm string) bool {
	if targetTenant == "" || targetTenant != p.Tenant || p.Subject == "" || api == "" || api != p.Audience || perm == "" {
		return false
	}
	for _, grant := range p.Permissions {
		if grant == perm {
			return true
		}
	}
	return false
}

// Booking is an example of a record loaded by ReserveCore. The tenant models
// exactly one property here. Enforce property assignments for a hotel chain.
type Booking struct {
	Tenant, Owner string
	Cancellable   bool
}

func CanCancel(p Principal, b Booking) bool {
	if !b.Cancellable || b.Owner == "" {
		return false
	}
	return Allows(p, b.Tenant, "hotel-api", "reservation:cancel:any") ||
		(p.Subject == b.Owner && Allows(p, b.Tenant, "hotel-api", "reservation:cancel:own"))
}
