package delivery

import (
	"context"
	"net"
	"time"

	"github.com/charles2ke/TitoMail/internal/email"
	"github.com/charles2ke/TitoMail/internal/spam"
	"github.com/charles2ke/TitoMail/internal/store"
)

// SpamRules checks a message from another server against the content rules
// and the configured blocklists. ip is nil if the message came through a
// gateway. The result is recorded in the message, where DeliverLocal finds
// it; it is nil if scoring is turned off.
func (d *Deliverer) SpamRules(ctx context.Context, ip net.IP, p *email.Message) []string {
	set, err := d.st.GetSpamSettings(ctx)
	if err != nil {
		d.log.Warn("reading the spam settings failed", "err", err)
		return nil
	}
	if !set.Enabled {
		return nil
	}
	return spam.HeaderParts(append(spam.Rules(p), spam.Blocklists(ctx, d.res, ip, d.opts.Blocklists)...))
}

// scoreSpam reports whether the message reaches the Junk threshold for u.
// Only mail that went through SpamRules is scored, not that of local users.
// Failures let the message through.
func (d *Deliverer) scoreSpam(ctx context.Context, u *store.User, p *email.Message) bool {
	score, ok := spam.HeaderScore(p)
	if !ok {
		return false
	}
	set, err := d.st.GetSpamSettings(ctx)
	if err != nil || !set.Enabled {
		return false
	}
	if _, err := d.st.ProcessTraining(ctx, u.ID, 20); err != nil {
		d.log.Warn("training the spam filter failed", "user", u.Email, "err", err)
	}
	prob, ready, err := d.st.SpamProbability(ctx, u.ID, p)
	if err != nil {
		d.log.Warn("asking the spam filter failed", "user", u.Email, "err", err)
	}
	if ready && err == nil {
		score += spam.BayesPoints(prob)
	}
	junk := score >= set.Threshold
	d.log.Debug("spam score", "user", u.Email, "score", score, "probability", prob, "trained", ready, "junk", junk)
	return junk
}

// TrainSpam learns from messages that users moved into or out of Junk until
// ctx is done.
func (d *Deliverer) TrainSpam(ctx context.Context) {
	t := time.NewTicker(5 * time.Second)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
		for ctx.Err() == nil {
			n, err := d.st.ProcessTraining(ctx, 0, 100)
			if err != nil && ctx.Err() == nil {
				d.log.Warn("training the spam filter failed", "err", err)
			}
			if err != nil || n < 100 {
				break
			}
		}
	}
}
