package pgcrypto

import (
	"context"
	"errors"
	"testing"
	"time"

	"stuntgres/internal/workadmission"
)

// These package-function witnesses supplement the public SQL lifecycle tests.
func pgcryptoAdmissionCases() []struct {
	name  string
	class workadmission.Class
	run   func(context.Context) (string, error)
	want  string
} {
	return []struct {
		name  string
		class workadmission.Class
		run   func(context.Context) (string, error)
		want  string
	}{
		{"bcrypt", workadmission.WorkPasswordBcrypt, func(ctx context.Context) (string, error) {
			return pgcryptoBcrypt(ctx, "U*U", "$2a$05$CCCCCCCCCCCCCCCCCCCCC.")
		}, "$2a$05$CCCCCCCCCCCCCCCCCCCCC.E5YPO9kmyuRGyh0XouQYb4YMJKvyOeW"},
		{"sha", workadmission.WorkPasswordSHA, func(ctx context.Context) (string, error) {
			return pgcryptoSHA(ctx, nil, "Hello world!", "$5$saltstring")
		}, "$5$saltstring$5B8vYYiY.CVt1RlTTf8KbXBH3hsxY/GNooZaBBGWEc5"},
	}
}

func TestPgcryptoWorkAdmissionRefusalAndWrongClass(t *testing.T) {
	refused := errors.New("credits refused")
	for _, tc := range pgcryptoAdmissionCases() {
		t.Run(tc.name, func(t *testing.T) {
			policy := func(_ context.Context, class workadmission.Class) error {
				if class == tc.class {
					return refused
				}
				return nil
			}
			inert := workadmission.With(context.Background(), policy)
			if got, err := tc.run(inert); err != nil || got != tc.want {
				t.Fatalf("inert policy: %q %v", got, err)
			}
			if got, err := tc.run(workadmission.Activate(inert)); err != refused || got != "" {
				t.Fatalf("refusal: %q %v", got, err)
			}
			wrong := workadmission.WorkPatternNormalize
			if wrong == tc.class {
				wrong = workadmission.WorkPatternMatch
			}
			ctx := workadmission.Activate(workadmission.With(context.Background(), func(_ context.Context, class workadmission.Class) error {
				if class == wrong {
					return refused
				}
				return nil
			}))
			if got, err := tc.run(ctx); err != nil || got != tc.want {
				t.Fatalf("wrong class affected provider: %q %v", got, err)
			}
		})
	}
}

func TestPgcryptoWorkAdmissionControlledCancellation(t *testing.T) {
	for _, tc := range pgcryptoAdmissionCases() {
		t.Run(tc.name, func(t *testing.T) {
			parent, cancel := context.WithCancelCause(context.Background())
			defer cancel(nil)
			deadline, stop := context.WithTimeout(parent, 5*time.Second)
			defer stop()
			entered := make(chan struct{})
			ctx := workadmission.Activate(workadmission.With(deadline, func(ctx context.Context, class workadmission.Class) error {
				if class != tc.class {
					return nil
				}
				close(entered)
				<-ctx.Done()
				return ctx.Err()
			}))
			type result struct {
				value string
				err   error
			}
			done := make(chan result, 1)
			go func() { value, err := tc.run(ctx); done <- result{value, err} }()
			select {
			case <-entered:
			case result := <-done:
				t.Fatalf("provider finished before admission: %#v", result)
			case <-deadline.Done():
				cancel(nil)
				<-done
				t.Fatal("provider never entered admission")
			}
			cause := errors.New("caller cause")
			cancel(cause)
			outcome := <-done
			if outcome.err != context.Canceled || outcome.value != "" || context.Cause(ctx) != cause {
				t.Fatalf("cancellation: %#v cause %v", outcome, context.Cause(ctx))
			}
		})
	}
}

func TestPgcryptoWorkAdmissionLazyPrecedence(t *testing.T) {
	refused := errors.New("unexpected admission")
	ctx := workadmission.Activate(workadmission.With(context.Background(), func(context.Context, workadmission.Class) error { return refused }))
	if _, err := pgcryptoBcrypt(ctx, "x", "$2a$03$......................"); err == nil || err == refused {
		t.Fatal("bcrypt salt precedence", err)
	}
	if _, err := pgcryptoSHA(ctx, nil, "x", "$5$rounds=x$salt"); err == nil || err == refused {
		t.Fatal("SHA setting precedence", err)
	}
}
