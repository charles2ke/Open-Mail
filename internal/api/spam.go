package api

import (
	"fmt"
	"net/http"

	"github.com/charles2ke/TitoMail/internal/spam"
	"github.com/charles2ke/TitoMail/internal/store"
)

func (a *API) spamRoutes() {
	a.handle("GET /api/spam", a.getSpamFilter)
	a.handle("POST /api/spam/train", a.trainSpamFilter)
	a.handle("DELETE /api/spam", a.resetSpamFilter)
	a.handleAdmin("GET /api/admin/spam", a.adminGetSpam)
	a.handleAdmin("PUT /api/admin/spam", a.adminSetSpam)
}

type spamFilterView struct {
	spam.Counts
	Required int  `json:"required"`
	Ready    bool `json:"ready"`
	Enabled  bool `json:"enabled"`
}

func (a *API) spamFilterView(r *http.Request, c *reqCtx) (*spamFilterView, error) {
	set, err := a.st.GetSpamSettings(r.Context())
	if err != nil {
		return nil, err
	}
	n, err := a.st.SpamTotals(r.Context(), c.user.ID)
	if err != nil {
		return nil, err
	}
	return &spamFilterView{Counts: n, Required: spam.MinTrained, Ready: n.Ready(), Enabled: set.Enabled}, nil
}

func (a *API) getSpamFilter(w http.ResponseWriter, r *http.Request, c *reqCtx) error {
	v, err := a.spamFilterView(r, c)
	if err != nil {
		return err
	}
	return ok(w, v)
}

func (a *API) trainSpamFilter(w http.ResponseWriter, r *http.Request, c *reqCtx) error {
	if _, err := a.st.TrainExisting(r.Context(), c.user.ID); err != nil {
		return err
	}
	for {
		n, err := a.st.ProcessTraining(r.Context(), c.user.ID, 200)
		if err != nil {
			return err
		}
		if n < 200 {
			break
		}
	}
	return a.getSpamFilter(w, r, c)
}

func (a *API) resetSpamFilter(w http.ResponseWriter, r *http.Request, c *reqCtx) error {
	if err := a.st.ResetSpamFilter(r.Context(), c.user.ID); err != nil {
		return err
	}
	return a.getSpamFilter(w, r, c)
}

func (a *API) adminGetSpam(w http.ResponseWriter, r *http.Request, _ *reqCtx) error {
	set, err := a.st.GetSpamSettings(r.Context())
	if err != nil {
		return err
	}
	return ok(w, set)
}

func (a *API) adminSetSpam(w http.ResponseWriter, r *http.Request, c *reqCtx) error {
	var set store.SpamSettings
	if err := decode(w, r, &set, 0); err != nil {
		return err
	}
	if err := a.st.SetSpamSettings(r.Context(), set); err != nil {
		return err
	}
	detail := "off"
	if set.Enabled {
		detail = fmt.Sprintf("threshold %.1f", set.Threshold)
	}
	a.audit(r, c.user.Email, "spam.settings", "", detail)
	return ok(w, set)
}
