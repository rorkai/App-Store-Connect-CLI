package validation

import (
	"strings"
	"testing"
)

func TestReviewDetailsChecks_MissingDetails(t *testing.T) {
	checks := reviewDetailsChecks(nil)
	if !hasCheckID(checks, "review_details.missing") {
		t.Fatalf("expected review_details.missing check, got %v", checks)
	}
}

func TestReviewDetailsChecks_MissingContactFields(t *testing.T) {
	checks := reviewDetailsChecks(&ReviewDetails{
		ID: "detail-1",
		// All contact fields empty.
	})

	needFields := map[string]bool{
		"contactFirstName": false,
		"contactLastName":  false,
		"contactEmail":     false,
		"contactPhone":     false,
	}

	for _, c := range checks {
		if c.ID != "review_details.missing_field" {
			continue
		}
		if _, ok := needFields[c.Field]; ok {
			needFields[c.Field] = true
		}
	}

	for field, found := range needFields {
		if !found {
			t.Fatalf("expected missing field check for %s, got %v", field, checks)
		}
	}
}

func TestReviewDetailsChecks_DemoAccountRequiredMissingCredentials(t *testing.T) {
	checks := reviewDetailsChecks(&ReviewDetails{
		ID:                  "detail-1",
		ContactFirstName:    "A",
		ContactLastName:     "B",
		ContactEmail:        "a@example.com",
		ContactPhone:        "+1 555 010 1234",
		DemoAccountRequired: true,
		// Missing demo account name/password.
	})

	needFields := map[string]bool{
		"demoAccountName":     false,
		"demoAccountPassword": false,
	}

	for _, c := range checks {
		if c.ID != "review_details.missing_field" {
			continue
		}
		if _, ok := needFields[c.Field]; ok {
			needFields[c.Field] = true
		}
	}

	for field, found := range needFields {
		if !found {
			t.Fatalf("expected missing field check for %s, got %v", field, checks)
		}
	}
}

func TestReviewDetailsChecks_Pass(t *testing.T) {
	checks := reviewDetailsChecks(&ReviewDetails{
		ID:                  "detail-1",
		ContactFirstName:    "A",
		ContactLastName:     "B",
		ContactEmail:        "a@example.com",
		ContactPhone:        "+1 555 010 1234",
		DemoAccountRequired: false,
	})
	if len(checks) != 0 {
		t.Fatalf("expected no checks, got %d (%v)", len(checks), checks)
	}
}

func TestReviewDetailsChecks_InvalidContactEmail(t *testing.T) {
	for _, email := range []string{"reviewer", "reviewer@", "@example.com", "reviewer example.com", "Reviewer <reviewer@example.com>"} {
		checks := reviewDetailsChecks(&ReviewDetails{
			ID:               "detail-1",
			ContactFirstName: "A",
			ContactLastName:  "B",
			ContactEmail:     email,
			ContactPhone:     "+1 555 010 1234",
		})
		if !hasCheckID(checks, "review_details.format.contact_email") {
			t.Fatalf("expected contact email format check for %q, got %+v", email, checks)
		}
		for _, check := range checks {
			if check.ID == "review_details.format.contact_email" && check.Severity != SeverityError {
				t.Fatalf("expected error severity for %q, got %+v", email, check)
			}
		}
	}
}

func TestReviewDetailsChecks_AcceptsValidContactEmails(t *testing.T) {
	for _, email := range []string{"reviewer@example.com", "  reviewer@example.com  ", "reviewer+app-review@example.co.uk"} {
		checks := reviewDetailsChecks(&ReviewDetails{
			ID:               "detail-1",
			ContactFirstName: "A",
			ContactLastName:  "B",
			ContactEmail:     email,
			ContactPhone:     "+1 555 010 1234",
		})
		if len(checks) != 0 {
			t.Fatalf("expected no checks for %q, got %+v", email, checks)
		}
	}
}

func TestReviewDetailsChecks_ImplausibleContactPhone(t *testing.T) {
	for _, phone := range []string{"123", "call me", "+1-555"} {
		checks := reviewDetailsChecks(&ReviewDetails{
			ID:               "detail-1",
			ContactFirstName: "A",
			ContactLastName:  "B",
			ContactEmail:     "a@example.com",
			ContactPhone:     phone,
		})
		if !hasCheckID(checks, "review_details.format.contact_phone") {
			t.Fatalf("expected contact phone format check for %q, got %+v", phone, checks)
		}
		for _, check := range checks {
			if check.ID == "review_details.format.contact_phone" && check.Severity != SeverityWarning {
				t.Fatalf("expected warning severity for %q, got %+v", phone, check)
			}
		}
	}
}

func TestReviewDetailsChecks_AcceptsPlausibleContactPhones(t *testing.T) {
	for _, phone := range []string{"5550101", "+1 (555) 010-1234", "+81 3-1234-5678", "+1 555 010 1234 ext. 42"} {
		checks := reviewDetailsChecks(&ReviewDetails{
			ID:               "detail-1",
			ContactFirstName: "A",
			ContactLastName:  "B",
			ContactEmail:     "a@example.com",
			ContactPhone:     phone,
		})
		if len(checks) != 0 {
			t.Fatalf("expected no checks for %q, got %+v", phone, checks)
		}
	}
}

func TestReviewDetailsChecks_PassWithDemoAccount(t *testing.T) {
	checks := reviewDetailsChecks(&ReviewDetails{
		ID:                  "detail-1",
		ContactFirstName:    "A",
		ContactLastName:     "B",
		ContactEmail:        "a@example.com",
		ContactPhone:        "+1 555 010 1234",
		DemoAccountRequired: true,
		DemoAccountName:     "demo",
		DemoAccountPassword: "pass",
	})
	if len(checks) != 0 {
		t.Fatalf("expected no checks, got %d (%v)", len(checks), checks)
	}
}

func TestReviewDetailsChecks_ReferenceText(t *testing.T) {
	checks := reviewDetailsChecks(&ReviewDetails{
		ID:                  "detail-1",
		ContactFirstName:    "Dev",
		ContactLastName:     "Support",
		ContactEmail:        "dev@example.com",
		ContactPhone:        "+1 408 555 0100",
		DemoAccountPassword: "@env:ASC_DEMO_ACCOUNT_PASSWORD",
		DemoAccountName:     "@file:/tmp/review user.txt",
		Notes:               "Use @file:notes.txt as a sample",
	})
	if len(checks) != 2 || checks[0].Field != "demoAccountName" {
		t.Fatalf("checks = %+v", checks)
	}
	checks = checks[1:]
	if checks[0].ID != "review_details.value_reference" || checks[0].Field != "demoAccountPassword" || checks[0].Severity != SeverityError {
		t.Fatalf("checks = %+v", checks)
	}
	if strings.Contains(checks[0].Message+checks[0].Remediation, "ASC_DEMO_ACCOUNT_PASSWORD") {
		t.Fatalf("check repeats the saved text: %+v", checks[0])
	}
}

func TestReviewDetailsChecks_ReferenceTextInNotesOnlyWarns(t *testing.T) {
	checks := reviewDetailsChecks(&ReviewDetails{
		ID:               "detail-1",
		ContactFirstName: "Dev",
		ContactLastName:  "Support",
		ContactEmail:     "dev@example.com",
		ContactPhone:     "+1 408 555 0100",
		Notes:            "@env:NAME",
	})
	if len(checks) != 1 || checks[0].ID != "review_details.value_reference" || checks[0].Field != "notes" || checks[0].Severity != SeverityWarning {
		t.Fatalf("checks = %+v, want one warning", checks)
	}
}

func TestReviewDetailsChecks_DemoCredentialPermutations(t *testing.T) {
	for _, required := range []bool{false, true} {
		for _, hasName := range []bool{false, true} {
			for _, hasPassword := range []bool{false, true} {
				for _, hasNotes := range []bool{false, true} {
					name := ""
					if hasName {
						name = "reviewer@example.com"
					}
					password := ""
					if hasPassword {
						password = "app-specific-password"
					}
					notes := ""
					if hasNotes {
						notes = "Reviewer can use the guest flow from the welcome screen."
					}

					caseName := strings.Join([]string{
						"required=" + boolLabel(required),
						"name=" + boolLabel(hasName),
						"password=" + boolLabel(hasPassword),
						"notes=" + boolLabel(hasNotes),
					}, "/")

					t.Run(caseName, func(t *testing.T) {
						checks := reviewDetailsChecks(&ReviewDetails{
							ID:                  "detail-1",
							ContactFirstName:    "A",
							ContactLastName:     "B",
							ContactEmail:        "a@example.com",
							ContactPhone:        "+1 555 010 1234",
							DemoAccountRequired: required,
							DemoAccountName:     name,
							DemoAccountPassword: password,
							Notes:               notes,
						})

						expectedMissing := map[string]bool{}
						if required {
							if !hasName {
								expectedMissing["demoAccountName"] = false
							}
							if !hasPassword {
								expectedMissing["demoAccountPassword"] = false
							}
						}

						foundMissing := map[string]bool{}
						for _, check := range checks {
							if check.ID != "review_details.missing_field" {
								t.Fatalf("unexpected check for %s: %+v", caseName, check)
							}
							if _, ok := expectedMissing[check.Field]; !ok {
								t.Fatalf("unexpected missing field for %s: %+v", caseName, check)
							}
							foundMissing[check.Field] = true
							if !strings.Contains(check.Remediation, "demoAccountRequired=true") {
								t.Fatalf("expected remediation to mention explicit opt-in for %s: %+v", caseName, check)
							}
							if !strings.Contains(check.Remediation, "notes") {
								t.Fatalf("expected remediation to mention notes for %s: %+v", caseName, check)
							}
						}

						if len(expectedMissing) != len(foundMissing) {
							t.Fatalf("expected %d missing fields for %s, got %d (%+v)", len(expectedMissing), caseName, len(foundMissing), checks)
						}
						for field := range expectedMissing {
							if !foundMissing[field] {
								t.Fatalf("expected missing-field check for %s in %s, got %+v", field, caseName, checks)
							}
						}
						if !required && len(checks) != 0 {
							t.Fatalf("expected no demo credential checks when demoAccountRequired=false for %s, got %+v", caseName, checks)
						}
					})
				}
			}
		}
	}
}

func boolLabel(value bool) string {
	if value {
		return "true"
	}
	return "false"
}
