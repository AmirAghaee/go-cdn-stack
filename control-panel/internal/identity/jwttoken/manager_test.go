package jwttoken

import (
	"testing"
	"time"

	"github.com/AmirAghaee/go-cdn-stack/control-panel/internal/identity"
	"github.com/golang-jwt/jwt/v5"
)

func TestGenerateTokenFormat(t *testing.T) {
	const secret = "test signing key"
	const duration = time.Hour
	manager := New(secret, duration)

	signed, err := manager.Generate("user-123", "user@example.com")
	if err != nil {
		t.Fatal(err)
	}

	token, err := jwt.Parse(signed, func(*jwt.Token) (any, error) {
		return []byte(secret), nil
	}, jwt.WithValidMethods([]string{"HS256"}), jwt.WithExpirationRequired(), jwt.WithIssuedAt())
	if err != nil {
		t.Fatal(err)
	}
	claims := token.Claims.(jwt.MapClaims)
	if claims["user_id"] != "user-123" || claims["email"] != "user@example.com" {
		t.Fatalf("unexpected identity claims: %v", claims)
	}
	issuedAt, err := claims.GetIssuedAt()
	if err != nil || issuedAt == nil {
		t.Fatalf("issued at = %v, error = %v", issuedAt, err)
	}
	expiresAt, err := claims.GetExpirationTime()
	if err != nil || expiresAt == nil || expiresAt.Sub(issuedAt.Time) != duration {
		t.Fatalf("expiration = %v, issued at = %v, error = %v", expiresAt, issuedAt, err)
	}
}

func TestVerifyExistingToken(t *testing.T) {
	const secret = "test signing key"
	manager := New(secret, time.Hour)
	want := identity.Claims{UserID: "user-123", Email: "user@example.com"}

	for _, tc := range []struct {
		name       string
		method     jwt.SigningMethod
		signingKey any
		expiry     time.Duration
		wantValid  bool
	}{
		{name: "valid HS256", method: jwt.SigningMethodHS256, signingKey: []byte(secret), expiry: time.Hour, wantValid: true},
		{name: "valid HS512", method: jwt.SigningMethodHS512, signingKey: []byte(secret), expiry: time.Hour, wantValid: true},
		{name: "expired", method: jwt.SigningMethodHS256, signingKey: []byte(secret), expiry: -time.Hour},
		{name: "wrong key", method: jwt.SigningMethodHS256, signingKey: []byte("other key"), expiry: time.Hour},
		{name: "unsigned", method: jwt.SigningMethodNone, signingKey: jwt.UnsafeAllowNoneSignatureType, expiry: time.Hour},
	} {
		t.Run(tc.name, func(t *testing.T) {
			now := time.Now()
			token := jwt.NewWithClaims(tc.method, jwt.MapClaims{
				"user_id": want.UserID,
				"email":   want.Email,
				"iat":     now.Unix(),
				"exp":     now.Add(tc.expiry).Unix(),
			})
			signed, err := token.SignedString(tc.signingKey)
			if err != nil {
				t.Fatal(err)
			}

			claims, err := manager.Verify(signed)
			if tc.wantValid {
				if err != nil || claims != want {
					t.Fatalf("Verify() = %v, %v, want %v", claims, err, want)
				}
			} else if err == nil {
				t.Fatal("Verify() accepted an invalid token")
			}
		})
	}
}
