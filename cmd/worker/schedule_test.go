package main

import "testing"

func TestAvailabilityPolicyConfiguration(t *testing.T) {
	for _, tc := range []struct {
		policy, window, zone string
		valid                bool
	}{
		{"manual", "", "UTC", true}, {"manual", "09:00-17:00", "UTC", false},
		{"schedule", "09:00-17:00", "Asia/Kolkata", true}, {"schedule", "", "UTC", false},
		{"schedule", "09:00-17:00", "Missing/Zone", false}, {"idle", "", "UTC", false},
	} {
		_, err := availabilitySchedule(tc.policy, tc.window, tc.zone)
		if (err == nil) != tc.valid {
			t.Errorf("%+v: %v", tc, err)
		}
	}
}
