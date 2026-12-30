package access

import "testing"

func TestBookingAuthorization(t *testing.T) {
	own := "reservation:cancel:own"
	all := "reservation:cancel:any"
	b := Booking{"T1", "u1", true}
	for _, x := range []struct {
		name string
		p    Principal
		want bool
	}{
		{"owner", Principal{"T1", "u1", "hotel-api", []string{own}}, true},
		{"unrelated user", Principal{"T1", "u2", "hotel-api", []string{own}}, false},
		{"local manager", Principal{"T1", "u2", "hotel-api", []string{all}}, true},
		{"different tenant manager", Principal{"T2", "u2", "hotel-api", []string{all}}, false},
		{"different tenant same subject", Principal{"T2", "u1", "hotel-api", []string{own}}, false},
		{"wrong audience", Principal{"T1", "u1", "university-api", []string{all}}, false},
		{"no subject", Principal{"T1", "", "hotel-api", []string{all}}, false},
		{"no permission", Principal{"T1", "u1", "hotel-api", nil}, false},
	} {
		t.Run(x.name, func(t *testing.T) {
			if CanCancel(x.p, b) != x.want {
				t.Fatal("unexpected decision")
			}
		})
	}
	p := Principal{"T1", "u2", "hotel-api", []string{all}}
	for _, r := range []Booking{{"", "u1", true}, {"T1", "", true}, {"T1", "u1", false}} {
		if CanCancel(p, r) {
			t.Fatal(r)
		}
	}
}
