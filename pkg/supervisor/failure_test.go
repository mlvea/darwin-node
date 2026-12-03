package supervisor

import (
	"context"
	"testing"
)

func TestEmptyAdoptCountsFenceFailure(t *testing.T) {
	var got []string
	SetAdoptFailureHook(func(reason string) { got = append(got, reason) })
	t.Cleanup(func() { SetAdoptFailureHook(nil) })
	_, err := Adopt(context.Background(), AdoptRequest{})
	if err == nil {
		t.Fatal("expected adopt to fail")
	}
	if len(got) != 1 || got[0] != "fence" {
		t.Fatalf("reasons %v, err %v", got, err)
	}
}
