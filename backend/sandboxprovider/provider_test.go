package sandboxprovider

import (
	"context"
	"errors"
	"testing"

	"gorm.io/gorm"
)

type fakeProvider struct{}

func (fakeProvider) ProvisionTemporarySandbox(context.Context, *gorm.DB, uint, Request) (Sandbox, error) {
	return Sandbox{Name: "ok"}, nil
}
func (fakeProvider) DeleteTemporarySandbox(context.Context, *gorm.DB, uint, string) error { return nil }

func TestRegisterCurrentAndDuplicates(t *testing.T) {
	Clear()
	defer Clear()
	if _, err := Current(); !errors.Is(err, ErrNoProvider) {
		t.Fatalf("expected ErrNoProvider, got %v", err)
	}
	if err := Register(nil); !errors.Is(err, ErrNilProvider) {
		t.Fatalf("expected ErrNilProvider, got %v", err)
	}
	if err := Register(fakeProvider{}); err != nil {
		t.Fatalf("register: %v", err)
	}
	if err := Register(fakeProvider{}); !errors.Is(err, ErrProviderRegistered) {
		t.Fatalf("expected duplicate rejection, got %v", err)
	}
	p, err := Current()
	if err != nil || p == nil {
		t.Fatalf("current = %v, %v", p, err)
	}
	sandbox, err := p.ProvisionTemporarySandbox(context.Background(), nil, 1, Request{Name: "x"})
	if err != nil || sandbox.Name != "ok" {
		t.Fatalf("unexpected sandbox %+v %v", sandbox, err)
	}
}
