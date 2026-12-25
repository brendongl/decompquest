package main

import "testing"

const testPin = "fedcba9876543210fedcba9876543210fedcba98"

func TestProjectAvailableOnlyForUnfinishedSupportedWork(t *testing.T) {
	tests := []struct {
		name string
		p    Project
		want bool
	}{
		{"active", Project{Pin: testPin, Supported: true, ProgressPct: 64}, true},
		{"unsupported", Project{Supported: false, ProgressPct: 64}, false},
		{"nobody checked its build scripts", Project{Supported: true, ProgressPct: 64}, false},
		{"finished flag", Project{Pin: testPin, Supported: true, Finished: true, ProgressPct: 99}, false},
		{"finished percentage", Project{Pin: testPin, Supported: true, ProgressPct: 99.995}, false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := projectAvailable(tt.p); got != tt.want {
				t.Fatalf("projectAvailable()=%v, want %v", got, tt.want)
			}
		})
	}
}
