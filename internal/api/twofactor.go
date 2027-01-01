package api

import (
	"encoding/base64"
	"errors"
	"net/http"

	"rsc.io/qr"

	"github.com/charles2ke/TitoMail/internal/auth"
	"github.com/charles2ke/TitoMail/internal/store"
	"github.com/charles2ke/TitoMail/internal/totp"
)

func (a *API) twoFactorRoutes() {
	a.handle("GET /api/account/2fa", a.getTwoFactor)
	a.handle("POST /api/account/2fa/setup", a.setupTwoFactor)
	a.handle("POST /api/account/2fa/enable", a.enableTwoFactor)
	a.handle("POST /api/account/2fa/disable", a.disableTwoFactor)
	a.handle("POST /api/account/2fa/recovery-codes", a.resetRecoveryCodes)
	a.handle("GET /api/account/app-passwords", a.listAppPasswords)
	a.handle("POST /api/account/app-passwords", a.createAppPassword)
	a.handle("DELETE /api/account/app-passwords/{id}", a.deleteAppPassword)
	a.handleAdmin("DELETE /api/admin/users/{id}/2fa", a.adminResetTwoFactor)
}

// confirmation proves again that the person at the keyboard is the user.
type confirmation struct {
	Password string `json:"password"`
	Code     string `json:"code"`
}

// confirmPassword checks the signed-in user's password.
func (a *API) confirmPassword(r *http.Request, c *reqCtx, password string) error {
	return confirmErr(a.auth.VerifyPassword(r.Context(), a.clientAddr(r), c.user.Email, password))
}

// confirmBoth checks the signed-in user's password and two-factor code.
func (a *API) confirmBoth(r *http.Request, c *reqCtx, conf confirmation) error {
	_, _, err := a.auth.LoginWeb(r.Context(), a.clientAddr(r), c.user.Email, conf.Password, conf.Code)
	return confirmErr(err)
}

// confirmErr avoids status 401, which means that the session has ended.
func confirmErr(err error) error {
	switch {
	case errors.Is(err, store.ErrInvalidCredentials):
		return errStatus(http.StatusForbidden, "your current password is incorrect")
	case errors.Is(err, auth.ErrTwoFactorRequired), errors.Is(err, auth.ErrWrongCode):
		return errStatus(http.StatusForbidden, "%s", err.Error())
	}
	return err
}

func (a *API) getTwoFactor(w http.ResponseWriter, r *http.Request, c *reqCtx) error {
	st, err := a.st.GetTwoFactor(r.Context(), c.user.ID)
	if err != nil {
		return err
	}
	return ok(w, st)
}

func (a *API) setupTwoFactor(w http.ResponseWriter, r *http.Request, c *reqCtx) error {
	var req confirmation
	if err := decode(w, r, &req, 0); err != nil {
		return err
	}
	secret, err := a.auth.BeginTwoFactor(r.Context(), a.clientAddr(r), c.user.ID, c.user.Email, req.Password, c.token, a.sessions)
	if err != nil {
		return confirmErr(err)
	}
	uri := totp.URL(secret, a.opts.Hostname, c.user.Email)
	code, err := qr.Encode(uri, qr.M)
	if err != nil {
		return err
	}
	return ok(w, map[string]string{"secret": secret, "uri": uri,
		"qr": "data:image/png;base64," + base64.StdEncoding.EncodeToString(code.PNG())})
}

func (a *API) enableTwoFactor(w http.ResponseWriter, r *http.Request, c *reqCtx) error {
	var req confirmation
	if err := decode(w, r, &req, 0); err != nil {
		return err
	}
	codes, err := a.auth.EnableTwoFactor(r.Context(), c.user.ID, c.user.Email, req.Code, c.token, a.sessions)
	if err != nil {
		return err
	}
	a.audit(r, c.user.Email, "2fa.enable", c.user.Email, "")
	return ok(w, map[string][]string{"recovery_codes": codes})
}

func (a *API) disableTwoFactor(w http.ResponseWriter, r *http.Request, c *reqCtx) error {
	var req confirmation
	if err := decode(w, r, &req, 0); err != nil {
		return err
	}
	if err := a.auth.DisableTwoFactor(r.Context(), a.clientAddr(r), c.user.Email, req.Password, req.Code, c.token, a.sessions); err != nil {
		return confirmErr(err)
	}
	a.audit(r, c.user.Email, "2fa.disable", c.user.Email, "")
	return ok(w, map[string]bool{"ok": true})
}

func (a *API) resetRecoveryCodes(w http.ResponseWriter, r *http.Request, c *reqCtx) error {
	var req confirmation
	if err := decode(w, r, &req, 0); err != nil {
		return err
	}
	if !c.user.TwoFactor {
		return badRequest("two-factor authentication is off")
	}
	if err := a.confirmBoth(r, c, req); err != nil {
		return err
	}
	codes, err := a.st.ResetRecoveryCodes(r.Context(), c.user.ID)
	if err != nil {
		return err
	}
	a.audit(r, c.user.Email, "2fa.recovery_codes", c.user.Email, "created new recovery codes")
	return ok(w, map[string][]string{"recovery_codes": codes})
}

func (a *API) listAppPasswords(w http.ResponseWriter, r *http.Request, c *reqCtx) error {
	list, err := a.st.ListAppPasswords(r.Context(), c.user.ID)
	if err != nil {
		return err
	}
	return ok(w, list)
}

func (a *API) createAppPassword(w http.ResponseWriter, r *http.Request, c *reqCtx) error {
	var req struct {
		Name     string `json:"name"`
		Password string `json:"password"`
	}
	if err := decode(w, r, &req, 0); err != nil {
		return err
	}
	// An app password outlives the session, so a session alone, for example
	// on an unlocked computer, must not suffice to create one.
	ap, secret, err := a.auth.CreateAppPassword(r.Context(), a.clientAddr(r), c.user.Email, req.Password, req.Name, c.token, a.sessions)
	if err != nil {
		return confirmErr(err)
	}
	a.audit(r, c.user.Email, "app_password.create", c.user.Email, ap.Name)
	return writeJSON(w, http.StatusCreated, map[string]any{"app_password": ap, "secret": secret})
}

func (a *API) deleteAppPassword(w http.ResponseWriter, r *http.Request, c *reqCtx) error {
	id, err := pathID(r, "id")
	if err != nil {
		return err
	}
	name, err := a.st.DeleteAppPassword(r.Context(), c.user.ID, id)
	if err != nil {
		return err
	}
	a.audit(r, c.user.Email, "app_password.revoke", c.user.Email, name)
	return ok(w, map[string]bool{"ok": true})
}

// adminResetTwoFactor turns two-factor authentication off for a user who
// lost both the authenticator app and the recovery codes.
func (a *API) adminResetTwoFactor(w http.ResponseWriter, r *http.Request, c *reqCtx) error {
	id, err := pathID(r, "id")
	if err != nil {
		return err
	}
	if id == c.user.ID {
		return badRequest("turn off your own two-factor authentication in Settings")
	}
	u, err := a.st.GetUser(r.Context(), id)
	if err != nil {
		return err
	}
	if err := a.st.DisableTwoFactor(r.Context(), id); err != nil {
		return err
	}
	a.audit(r, c.user.Email, "2fa.reset", u.Email, "")
	return ok(w, map[string]bool{"ok": true})
}
