package auth

import (
	"context"
	"database/sql"
	"errors"
	"strings"

	"github.com/hoshimoe/hoshiki/authstate"
	"github.com/hoshimoe/hoshiki/internal/config"
	"github.com/hoshimoe/hoshiki/internal/store"
)

type userInfo struct {
	Sub           string `json:"sub"`
	Name          string `json:"name"`
	Email         string `json:"email"`
	EmailVerified bool   `json:"email_verified"`
}

func setupAdminKey(cfg config.Config) string {
	return "oidc_setup_admin_" + digest(cfg.OIDC.Issuer+"\x00"+cfg.Setup.AdminEmail)
}

// The callback calls this only after issuer, ID token, UserInfo subject and
// active access token have been verified. An email can select the account once;
// subsequent email ownership changes cannot replace the bound subject.
func (m *Manager) bindSetupAdministrator(ctx context.Context, user userInfo) error {
	if m.cfg.Setup.AdminEmail == "" || user.Sub == "" || !user.EmailVerified || strings.ToLower(strings.TrimSpace(user.Email)) != m.cfg.Setup.AdminEmail {
		return nil
	}
	return m.state.BindAuthAdministrator(ctx, setupAdminKey(m.cfg), user.Sub)
}

// IsSetupAdministrator uses the same persisted issuer and subject binding for
// both session creation and server-side authorization on later requests.
func IsSetupAdministrator(ctx context.Context, db *sql.DB, cfg config.Config, issuer, subject string) (bool, error) {
	return IsSetupAdministratorWithStore(ctx, store.WrapSQL(db, "sqlite"), cfg, issuer, subject)
}

func IsSetupAdministratorWithStore(ctx context.Context, state authstate.Store, cfg config.Config, issuer, subject string) (bool, error) {
	if !cfg.AuthEnabled() || cfg.Setup.AdminEmail == "" || issuer != cfg.OIDC.Issuer || subject == "" {
		return false, nil
	}
	owner, err := state.AuthAdministrator(ctx, setupAdminKey(cfg))
	if errors.Is(err, authstate.ErrNotFound) {
		return false, nil
	}
	if err != nil || owner == "" {
		return false, ErrUnavailable
	}
	return owner == subject, nil
}
