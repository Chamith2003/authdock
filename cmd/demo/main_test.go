package main

import "testing"

func TestExamples(t *testing.T) {
	for _, d := range run() {
		if d.actual != d.want {
			t.Errorf("%s got %t, want %t", d.name, d.actual, d.want)
		}
	}
}
