package snitch

import "testing"

func FuzzRedactSensitiveText(f *testing.F) {
	f.Add("Authorization: Bearer eyJhbGciOiJFUzI1NiJ9.payload.sig")
	f.Add("password=mySuperSecret123")
	f.Add("https://s3.amazonaws.com/bucket/obj?X-Amz-Signature=deadbeef123456")
	f.Add("-----BEGIN PRIVATE KEY-----\nMIGHAgEAMBMGByqGSM49AgEG\n-----END PRIVATE KEY-----")
	f.Add("normal log line without secrets")

	f.Fuzz(func(t *testing.T, input string) {
		out, _ := redactSensitiveText(input)
		if len(input) > maxRedactionFieldBytes && out != oversizedFieldMarker {
			t.Fatalf("oversized input (%d bytes) was not replaced by oversizedFieldMarker", len(input))
		}
		out2, changed2 := redactSensitiveText(out)
		if out2 != out {
			t.Fatalf("redactSensitiveText not idempotent:\nin:   %q\nout1: %q\nout2: %q (changed2=%v)", input, out, out2, changed2)
		}
	})
}
