package otp_test

import (
	"context"
	"fmt"
	"sync"
	"testing"

	"marigold/internal/auth/otp"
)

// The Recorder is the Sender of tests and of a process without a real sender.
var _ otp.Sender = (*otp.Recorder)(nil)

// Invented contacts: nobody is behind them.
const (
	contactEmail = "guest-7f3a@example.com"
	contactPhone = "+8801700000000"
)

// AC-03-22: Last of a contact that was never sent to returns "" and false.
func TestRecorderLastBeforeAnySendIsEmpty(t *testing.T) {
	r := otp.NewRecorder()
	for _, contact := range []string{contactEmail, contactPhone, ""} {
		if code, ok := r.Last(contact); code != "" || ok {
			t.Errorf("Last(%q) on an empty Recorder = %q, %v, want \"\", false", contact, code, ok)
		}
	}
}

// AC-03-22: Send returns nil and makes its code the value of Last for that
// contact; a second Send to the same contact replaces the first; another
// contact is independent.
func TestRecorderReturnsTheLastCodePerContact(t *testing.T) {
	r := otp.NewRecorder()
	ctx := t.Context()

	if err := r.Send(ctx, contactEmail, "048213"); err != nil {
		t.Fatalf("Send returned the error %v, want nil", err)
	}
	if code, ok := r.Last(contactEmail); code != "048213" || !ok {
		t.Errorf("Last after one Send = %q, %v, want \"048213\", true", code, ok)
	}
	if code, ok := r.Last(contactPhone); code != "" || ok {
		t.Errorf("Last of a contact never sent to = %q, %v, want \"\", false", code, ok)
	}

	if err := r.Send(ctx, contactEmail, "771902"); err != nil {
		t.Fatalf("the second Send returned the error %v, want nil", err)
	}
	if code, ok := r.Last(contactEmail); code != "771902" || !ok {
		t.Errorf("Last after two Sends = %q, %v, want the second code \"771902\", true", code, ok)
	}

	if err := r.Send(ctx, contactPhone, "000001"); err != nil {
		t.Fatalf("Send to another contact returned the error %v, want nil", err)
	}
	if code, ok := r.Last(contactPhone); code != "000001" || !ok {
		t.Errorf("Last of the second contact = %q, %v, want \"000001\", true", code, ok)
	}
	if code, ok := r.Last(contactEmail); code != "771902" || !ok {
		t.Errorf("Last of the first contact after a Send to another = %q, %v, want \"771902\", true", code, ok)
	}
}

// AC-03-22: contacts are compared byte for byte: another case, surrounding
// white space and a prefix are other contacts.
func TestRecorderComparesContactsByteForByte(t *testing.T) {
	r := otp.NewRecorder()
	if err := r.Send(t.Context(), contactEmail, "048213"); err != nil {
		t.Fatalf("Send returned the error %v, want nil", err)
	}
	for _, other := range []string{
		"Guest-7F3A@example.com",
		" " + contactEmail,
		contactEmail + " ",
		contactEmail[:len(contactEmail)-1],
		"",
	} {
		if code, ok := r.Last(other); code != "" || ok {
			t.Errorf("Last(%q) = %q, %v after a Send to %q, want \"\", false", other, code, ok, contactEmail)
		}
	}
}

// AC-03-22: Send does not look at its context: it records and returns nil for
// a context that has ended.
func TestRecorderSendIgnoresItsContext(t *testing.T) {
	r := otp.NewRecorder()
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if err := r.Send(ctx, contactPhone, "135790"); err != nil {
		t.Fatalf("Send with a cancelled context returned the error %v, want nil", err)
	}
	if code, ok := r.Last(contactPhone); code != "135790" || !ok {
		t.Errorf("Last after a Send with a cancelled context = %q, %v, want \"135790\", true", code, ok)
	}
}

// AC-03-22: sixteen goroutines send and read at the same time. Afterwards the
// code of each goroutine's own contact is the last one it sent, and the code
// of the contact they share is one that was sent.
func TestRecorderIsSafeForConcurrentUse(t *testing.T) {
	const (
		goroutines = 16
		rounds     = 200
		shared     = "shared-7f3a@example.com"
	)
	r := otp.NewRecorder()
	ctx := t.Context()
	own := func(g int) string { return fmt.Sprintf("guest-%02d@example.com", g) }
	code := func(g, i int) string { return fmt.Sprintf("%02d%04d", g, i) }

	start := make(chan struct{})
	var wg sync.WaitGroup
	for g := range goroutines {
		wg.Go(func() {
			<-start
			for i := range rounds {
				if err := r.Send(ctx, own(g), code(g, i)); err != nil {
					t.Errorf("Send returned the error %v, want nil", err)
				}
				if err := r.Send(ctx, shared, code(g, i)); err != nil {
					t.Errorf("Send returned the error %v, want nil", err)
				}
				if got, ok := r.Last(own(g)); !ok || got != code(g, i) {
					t.Errorf("Last(%q) = %q, %v right after Send(%q), want that code", own(g), got, ok, code(g, i))
				}
				if got, ok := r.Last(shared); !ok || len(got) != 6 {
					t.Errorf("Last of the shared contact = %q, %v, want one of the codes sent", got, ok)
				}
			}
		})
	}
	close(start)
	wg.Wait()

	for g := range goroutines {
		if got, ok := r.Last(own(g)); !ok || got != code(g, rounds-1) {
			t.Errorf("Last(%q) = %q, %v, want the last code %q", own(g), got, ok, code(g, rounds-1))
		}
	}
	got, ok := r.Last(shared)
	if !ok {
		t.Fatal("Last of the shared contact reports no code after 3200 Sends")
	}
	sent := false
	for g := range goroutines {
		// The last code of the shared contact is the last one of some goroutine
		// only if that goroutine sent last; any round of any goroutine is valid.
		for i := range rounds {
			if got == code(g, i) {
				sent = true
			}
		}
	}
	if !sent {
		t.Errorf("Last of the shared contact = %q, a code nobody sent", got)
	}
}
