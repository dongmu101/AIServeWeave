package handler

import (
	"errors"
	"net/http"

	"AIServeWeave/service/aiServeWeaveControlPlane/internal/logic"
	"AIServeWeave/service/aiServeWeaveControlPlane/internal/svc"
	"AIServeWeave/service/aiServeWeaveControlPlane/internal/types"
)

func renderEmailSettings(v logic.EmailView) types.EmailSettings {
	return types.EmailSettings{
		Enabled: v.Enabled, Provider: v.Provider, SenderEmail: v.SenderEmail, SenderName: v.SenderName,
		SMTPHost: v.SMTPHost, SMTPPort: v.SMTPPort, SMTPUsername: v.SMTPUsername, SMTPSecurity: v.SMTPSecurity,
		HasSecret: v.HasSecret, SecretLast4: v.SecretLast4, UpdatedBy: v.UpdatedBy, UpdatedAt: v.UpdatedAt,
	}
}

// getEmailSettings reads the platform's email settings, without the secret.
//
// getEmailSettings 读取平台的邮件设置（不含密钥）。
func getEmailSettings(ctx *svc.ServiceContext) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		actor, ok := actorFrom(r.Context())
		if !ok {
			writeError(w, http.StatusUnauthorized, "unauthorized")
			return
		}
		status, err := ctx.Logic.GetEmailSettings(r.Context(), actor)
		if err != nil {
			respondErr(w, err)
			return
		}
		out := types.EmailSettingsResponse{Available: status.Available}
		if status.Settings != nil {
			view := renderEmailSettings(*status.Settings)
			out.Settings = &view
		}
		writeJSON(w, http.StatusOK, out)
	}
}

// putEmailSettings saves the platform's email settings.
//
// putEmailSettings 保存平台的邮件设置。
func putEmailSettings(ctx *svc.ServiceContext) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		actor, ok := actorFrom(r.Context())
		if !ok {
			writeError(w, http.StatusUnauthorized, "unauthorized")
			return
		}
		var req types.PutEmailSettingsRequest
		if !decode(w, r, &req) {
			return
		}
		view, err := ctx.Logic.PutEmailSettings(r.Context(), actor, logic.EmailInput{
			Enabled: req.Enabled, Provider: req.Provider, SenderEmail: req.SenderEmail, SenderName: req.SenderName,
			Secret: req.Secret, SMTPHost: req.SMTPHost, SMTPPort: req.SMTPPort, SMTPUsername: req.SMTPUsername, SMTPSecurity: req.SMTPSecurity,
		})
		if err != nil {
			var refused *logic.EmailError
			if errors.As(err, &refused) {
				writeJSON(w, http.StatusBadRequest, types.EmailErrorResponse{Error: "the email settings were not saved", Code: refused.Code, Field: refused.Field})
				return
			}
			respondErr(w, err)
			return
		}
		writeJSON(w, http.StatusOK, renderEmailSettings(view))
	}
}

// deleteEmailSettings removes the platform's email settings.
//
// deleteEmailSettings 删除平台的邮件设置。
func deleteEmailSettings(ctx *svc.ServiceContext) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		actor, ok := actorFrom(r.Context())
		if !ok {
			writeError(w, http.StatusUnauthorized, "unauthorized")
			return
		}
		if err := ctx.Logic.DeleteEmailSettings(r.Context(), actor); err != nil {
			respondErr(w, err)
			return
		}
		w.WriteHeader(http.StatusNoContent)
	}
}

// sendTestEmail sends a test message with the saved settings: 204 when the
// provider accepted it, 404 when nothing is saved, 503 when it refused.
//
// sendTestEmail 用已保存的设置发送测试邮件：服务商接受时回答 204，未保存时回答 404，被拒时
// 回答 503。
func sendTestEmail(ctx *svc.ServiceContext) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		actor, ok := actorFrom(r.Context())
		if !ok {
			writeError(w, http.StatusUnauthorized, "unauthorized")
			return
		}
		var req types.TestEmailRequest
		if !decode(w, r, &req) {
			return
		}
		if err := ctx.Logic.SendTestEmail(r.Context(), actor, req.To); err != nil {
			respondErr(w, err)
			return
		}
		w.WriteHeader(http.StatusNoContent)
	}
}

// signupOptions tells the sign-up form whether to ask for a mailed code.
// It is public: it says only what the form itself would show.
//
// signupOptions 告诉注册表单是否需要邮件验证码。它是公开的：只说出表单本身会展示的内容。
func signupOptions(ctx *svc.ServiceContext) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		enabled, err := ctx.Logic.SignupVerificationEnabled(r.Context())
		if err != nil {
			respondErr(w, err)
			return
		}
		w.Header().Set("Cache-Control", "no-store")
		writeJSON(w, http.StatusOK, types.SignupOptionsResponse{EmailVerification: enabled})
	}
}
