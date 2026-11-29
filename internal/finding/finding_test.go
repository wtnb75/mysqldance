package finding

import "testing"

func TestFirstError(t *testing.T) {
	fs := []Finding{
		{ID: "C06", Severity: Info, Message: "info first"},
		{ID: "C07", Severity: Error, Message: "first error"},
		{ID: "C07", Severity: Error, Message: "second error"},
	}
	err := FirstError(fs)
	if err == nil || err.Error() != "first error" {
		t.Errorf("FirstError = %v, want the message of the first error finding", err)
	}
}

func TestFirstErrorNone(t *testing.T) {
	if err := FirstError(nil); err != nil {
		t.Errorf("FirstError(nil) = %v, want nil", err)
	}
	if err := FirstError([]Finding{{Severity: Warn, Message: "w"}, {Severity: OK}}); err != nil {
		t.Errorf("FirstError(no error findings) = %v, want nil", err)
	}
}
