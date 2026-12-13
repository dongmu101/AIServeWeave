package config_test

import (
	"testing"

	"AIServeWeave/service/aiServeWeaveControlPlane/internal/config"
)

func TestValidateEmailBrevo(t *testing.T) {
	cases := []struct {
		name  string
		brevo config.BrevoConf
		ok    bool
	}{
		{"off", config.BrevoConf{}, true},
		{"minimal", config.BrevoConf{APIKey: "xkeysib-k", SenderEmail: "no-reply@example.com"}, true},
		{"https base", config.BrevoConf{APIKey: "k", SenderEmail: "a@example.com", BaseURL: "https://api.brevo.com"}, true},
		{"loopback http base", config.BrevoConf{APIKey: "k", SenderEmail: "a@example.com", BaseURL: "http://127.0.0.1:8025"}, true},
		{"localhost http base", config.BrevoConf{APIKey: "k", SenderEmail: "a@example.com", BaseURL: "http://localhost:8025"}, true},
		{"missing sender", config.BrevoConf{APIKey: "k"}, false},
		{"display-name sender", config.BrevoConf{APIKey: "k", SenderEmail: "AISW <a@example.com>"}, false},
		{"remote http base", config.BrevoConf{APIKey: "k", SenderEmail: "a@example.com", BaseURL: "http://api.brevo.com"}, false},
		{"bad base", config.BrevoConf{APIKey: "k", SenderEmail: "a@example.com", BaseURL: "::"}, false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			cfg := validConfig()
			cfg.Email.Brevo = tc.brevo
			err := cfg.Validate()
			if tc.ok && err != nil {
				t.Fatalf("Validate = %v, want nil", err)
			}
			if !tc.ok && err == nil {
				t.Fatal("Validate = nil, want an error")
			}
		})
	}
}
