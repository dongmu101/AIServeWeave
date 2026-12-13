package gormstore_test

import (
	"context"
	"errors"
	"testing"
	"time"

	"gorm.io/gorm"

	"AIServeWeave/service/aiServeWeaveControlPlane/internal/model"
	"AIServeWeave/service/aiServeWeaveControlPlane/internal/store"
	"AIServeWeave/service/aiServeWeaveControlPlane/internal/store/gormstore"
)

func TestLiveEmailSettingsRoundTrip(t *testing.T) {
	migrationDatabases(t, func(t *testing.T, db *gorm.DB, _ string) {
		ctx := context.Background()
		st := gormstore.New(db)
		if err := st.Migrate(ctx); err != nil {
			t.Fatalf("Migrate: %v", err)
		}
		if _, err := st.GetEmailSettings(ctx); !errors.Is(err, store.ErrNotFound) {
			t.Fatalf("Get before saving = %v, want ErrNotFound", err)
		}
		first := time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC)
		row := model.EmailSettings{Enabled: true, Provider: model.EmailProviderSMTP, SenderEmail: "no-reply@example.com", SenderName: "AISW",
			SMTPHost: "smtp.example.com", SMTPPort: 587, SMTPUsername: "mailer", SMTPSecurity: "starttls",
			SecretCiphertext: "sealed", UpdatedBy: "plt_1", CreatedAt: first, UpdatedAt: first}
		if err := st.PutEmailSettings(ctx, &row); err != nil {
			t.Fatalf("Put: %v", err)
		}
		later := first.Add(time.Hour)
		row2 := model.EmailSettings{Enabled: false, Provider: model.EmailProviderBrevo, SenderEmail: "a@example.com",
			SecretCiphertext: "sealed2", SecretLast4: "abcd", UpdatedBy: "plt_2", CreatedAt: later, UpdatedAt: later}
		if err := st.PutEmailSettings(ctx, &row2); err != nil {
			t.Fatalf("second Put: %v", err)
		}
		got, err := st.GetEmailSettings(ctx)
		if err != nil {
			t.Fatalf("Get: %v", err)
		}
		if got.Enabled || got.Provider != model.EmailProviderBrevo || got.SMTPHost != "" || got.SMTPPort != 0 || got.SecretLast4 != "abcd" || got.UpdatedBy != "plt_2" {
			t.Errorf("saved row = %+v", got)
		}
		if !got.CreatedAt.Equal(first) || !got.UpdatedAt.Equal(later) {
			t.Errorf("times = %v / %v, want created kept and updated replaced", got.CreatedAt, got.UpdatedAt)
		}
		if err := st.DeleteEmailSettings(ctx); err != nil {
			t.Fatalf("Delete: %v", err)
		}
		if err := st.DeleteEmailSettings(ctx); !errors.Is(err, store.ErrNotFound) {
			t.Fatalf("second Delete = %v, want ErrNotFound", err)
		}
	})
}
