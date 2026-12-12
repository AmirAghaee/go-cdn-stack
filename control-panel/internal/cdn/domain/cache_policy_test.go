package domain

import (
	"errors"
	"testing"
)

func TestCachePolicyNormalize(t *testing.T) {
	policy, err := (CachePolicy{Path: " /media/* ", ContentType: " IMAGE/* ", Extensions: []string{".PNG", ".jpg", ".png"}}).Normalize()
	if err != nil {
		t.Fatal(err)
	}
	if !policy.Equal(CachePolicy{Path: "/media/*", ContentType: "image/*", Extensions: []string{".jpg", ".png"}}) {
		t.Fatalf("unexpected normalized policy: %+v", policy)
	}
	for _, spec := range []CachePolicy{
		{Path: "media/*"}, {Path: "/me*dia"}, {Path: "/media?x=1"},
		{ContentType: "image"}, {ContentType: "*/*"}, {ContentType: "image/jpeg; charset=utf-8"},
		{Extensions: []string{"png"}}, {Extensions: []string{".foo.bar"}},
	} {
		if _, err := spec.Normalize(); !errors.Is(err, ErrInvalid) {
			t.Errorf("Normalize(%+v) returned %v, want ErrInvalid", spec, err)
		}
	}
}
