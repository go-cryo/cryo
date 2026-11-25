package main

import (
	"bytes"
	"errors"
	"slices"
	"strings"
	"testing"

	"github.com/go-cryo/cryo/internal/controller"
	"github.com/govengers/config/v2"
	"github.com/govengers/mail/smtp"
)

func TestLoadConfiguration(t *testing.T) {
	tests := []struct {
		name        string
		environment map[string]string
		wantError   string
	}{
		{
			name: "valid with alerting and OIDC",
			environment: map[string]string{
				"PORT":              "9000",
				"SMTP_HOST":         "smtp.example.com",
				"ALERT_EMAIL_FROM":  "cryo@example.com",
				"ALERT_EMAIL_TO":    "ops@example.com, oncall@example.com",
				"AUTH_OIDC_ENABLED": "true",
				"OIDC_REDIRECT_URI": "https://cryo.example.com/auth/oidc/callback",
			},
		},
		{
			name:        "SMTP_HOST without ALERT_EMAIL_FROM",
			environment: map[string]string{"SMTP_HOST": "smtp.example.com", "ALERT_EMAIL_TO": "ops@example.com"},
			wantError:   "ALERT_EMAIL_FROM",
		},
		{
			name:        "API_BASE_URL other than /api/v1",
			environment: map[string]string{"API_BASE_URL": "/api/v2"},
			wantError:   "API_BASE_URL must be /api/v1",
		},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			for key, value := range test.environment {
				t.Setenv(key, value)
			}
			configuration, err := loadConfiguration()
			if test.wantError != "" {
				// The variable's name is what the operator reads in the crash log.
				if !errors.Is(err, errInvalidConfiguration) || !strings.Contains(err.Error(), test.wantError) {
					t.Fatalf("error = %v, want an invalid configuration naming %q", err, test.wantError)
				}
				return
			}
			if err != nil {
				t.Fatalf("loadConfiguration: %v", err)
			}
			if configuration.Port != 9000 || len(configuration.AlertEmailTo) != 2 || configuration.APIBaseURL != controller.BasePath {
				t.Fatalf("values not bound: %+v", configuration)
			}
		})
	}
}

func TestOIDCClientSecretIsMasked(t *testing.T) {
	t.Setenv("OIDC_CLIENT_SECRET", "client-secret-value")
	if _, err := loadConfiguration(); err != nil {
		t.Fatalf("loadConfiguration: %v", err)
	}
	var printed bytes.Buffer
	if err := config.Fprint(&printed); err != nil {
		t.Fatalf("Fprint: %v", err)
	}
	if strings.Contains(printed.String(), "client-secret-value") {
		t.Fatal("OIDC_CLIENT_SECRET printed in clear text")
	}
}

func TestSMTPSecurity(t *testing.T) {
	for port, want := range map[int]smtp.Security{465: smtp.SecurityTLS, 25: smtp.SecurityNone, 587: smtp.SecurityStartTLS, 2525: smtp.SecurityStartTLS} {
		if got := smtpSecurity(port); got != want {
			t.Errorf("smtpSecurity(%d) = %s, want %s", port, got, want)
		}
	}
}

func TestResticEnvironmentCarriesNoControllerCredentials(t *testing.T) {
	t.Setenv("AWS_ACCESS_KEY_ID", "controller-key")
	t.Setenv("SMTP_PASSWORD", "controller-secret")
	t.Setenv("HOME", "/home/cryo")

	configuration, err := loadConfiguration()
	if err != nil {
		t.Fatal(err)
	}
	variables := configuration.ResticEnvironment

	if !slices.Contains(variables, "HOME=/home/cryo") {
		t.Errorf("environment lacks HOME: %v", variables)
	}
	for _, leaked := range []string{"AWS_ACCESS_KEY_ID=controller-key", "SMTP_PASSWORD=controller-secret"} {
		if slices.Contains(variables, leaked) {
			t.Errorf("environment leaks %s", leaked)
		}
	}
}
