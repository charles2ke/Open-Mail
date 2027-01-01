package delivery

import (
	"context"
	"errors"
	"fmt"
)

// VirusScanner looks for malware in a raw message. It returns the name of
// what it found, or "" if the message is clean.
type VirusScanner interface {
	Scan(ctx context.Context, raw []byte) (string, error)
}

// ErrVirusScan is returned when a message can't be scanned at the moment.
var ErrVirusScan = errors.New("the virus scanner is not available, try again later")

// VirusError reports malware in a message that a user tried to send.
type VirusError struct{ Name string }

func (e *VirusError) Error() string {
	return fmt.Sprintf("the message was not sent because it contains malware (%s)", e.Name)
}

// ScansViruses reports whether a virus scanner is configured.
func (d *Deliverer) ScansViruses() bool { return d.opts.VirusScanner != nil }

// ScanVirus returns the name of the malware in a message, or "" if there is
// none or no scanner is configured. Without an answer of the scanner it
// returns ErrVirusScan, unless the administrator prefers unscanned mail.
func (d *Deliverer) ScanVirus(ctx context.Context, raw []byte) (string, error) {
	if d.opts.VirusScanner == nil {
		return "", nil
	}
	name, err := d.opts.VirusScanner.Scan(ctx, raw)
	if err != nil {
		d.log.Error("virus scan failed", "err", err, "size", len(raw), "accepted", d.opts.VirusFailOpen)
		if d.opts.VirusFailOpen {
			return "", nil
		}
		return "", ErrVirusScan
	}
	return name, nil
}

// scanOutgoing refuses messages of local users that contain malware.
func (d *Deliverer) scanOutgoing(ctx context.Context, user string, raw []byte) error {
	name, err := d.ScanVirus(ctx, raw)
	if err == nil && name != "" {
		d.log.Warn("malware in outgoing message", "user", user, "virus", name)
		return &VirusError{Name: name}
	}
	return err
}
