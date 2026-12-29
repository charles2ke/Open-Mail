package store

// schemaV8 tracks changes of events and contacts for CalDAV and CardDAV.
// Triggers keep the tables current, so that every way of changing an event
// or contact is covered.
const schemaV8 = `
-- The revision of the latest change; ETags and sync tokens are revisions.
CREATE TABLE dav_clock (id INTEGER PRIMARY KEY CHECK (id = 1), rev INTEGER NOT NULL);
INSERT INTO dav_clock(id, rev) VALUES (1, 1);

-- One calendar object per event UID: its series and changed instances.
-- Deleted objects stay so that clients can learn of the deletion.
CREATE TABLE dav_events (
	calendar_id INTEGER NOT NULL REFERENCES calendars(id) ON DELETE CASCADE,
	name TEXT NOT NULL,
	uid TEXT NOT NULL,
	rev INTEGER NOT NULL,
	deleted INTEGER NOT NULL DEFAULT 0,
	-- What the client stored that events have no columns for, such as
	-- alarms: an iCalendar object.
	extra BLOB,
	PRIMARY KEY (calendar_id, name)
) WITHOUT ROWID;
CREATE UNIQUE INDEX dav_events_uid ON dav_events(calendar_id, uid) WHERE deleted = 0;
CREATE INDEX dav_events_rev ON dav_events(calendar_id, rev);

INSERT INTO dav_events(calendar_id, name, uid, rev)
	SELECT calendar_id, lower(hex(randomblob(16))) || '.ics', uid, row_number() OVER () + 1
	FROM calendar_events GROUP BY calendar_id, uid;

CREATE TRIGGER dav_event_insert AFTER INSERT ON calendar_events BEGIN
	UPDATE dav_clock SET rev = rev + 1;
	INSERT INTO dav_events(calendar_id, name, uid, rev)
		SELECT NEW.calendar_id, lower(hex(randomblob(16))) || '.ics', NEW.uid, 0
		WHERE NOT EXISTS (SELECT 1 FROM dav_events WHERE calendar_id = NEW.calendar_id AND uid = NEW.uid AND deleted = 0);
	UPDATE dav_events SET rev = (SELECT rev FROM dav_clock)
		WHERE calendar_id = NEW.calendar_id AND uid = NEW.uid AND deleted = 0;
END;
CREATE TRIGGER dav_event_update AFTER UPDATE ON calendar_events BEGIN
	UPDATE dav_clock SET rev = rev + 1;
	INSERT INTO dav_events(calendar_id, name, uid, rev, extra)
		SELECT NEW.calendar_id, lower(hex(randomblob(16))) || '.ics', NEW.uid, 0,
			(SELECT extra FROM dav_events WHERE calendar_id = OLD.calendar_id AND uid = OLD.uid AND deleted = 0)
		WHERE NOT EXISTS (SELECT 1 FROM dav_events WHERE calendar_id = NEW.calendar_id AND uid = NEW.uid AND deleted = 0);
	UPDATE dav_events SET rev = (SELECT rev FROM dav_clock)
		WHERE calendar_id = NEW.calendar_id AND uid = NEW.uid AND deleted = 0;
	UPDATE dav_events SET rev = (SELECT rev FROM dav_clock), deleted = 1, extra = NULL
		WHERE calendar_id = OLD.calendar_id AND uid = OLD.uid AND deleted = 0
		AND NOT EXISTS (SELECT 1 FROM calendar_events WHERE calendar_id = OLD.calendar_id AND uid = OLD.uid);
END;
CREATE TRIGGER dav_event_delete AFTER DELETE ON calendar_events BEGIN
	UPDATE dav_clock SET rev = rev + 1;
	UPDATE dav_events SET rev = (SELECT rev FROM dav_clock)
		WHERE calendar_id = OLD.calendar_id AND uid = OLD.uid AND deleted = 0;
	UPDATE dav_events SET deleted = 1, extra = NULL
		WHERE calendar_id = OLD.calendar_id AND uid = OLD.uid AND deleted = 0
		AND NOT EXISTS (SELECT 1 FROM calendar_events WHERE calendar_id = OLD.calendar_id AND uid = OLD.uid);
END;

-- Address book cards. contact_id is the contact with the card's address;
-- cards without an address, or with one another card has, have none.
CREATE TABLE dav_cards (
	user_id INTEGER NOT NULL REFERENCES users(id) ON DELETE CASCADE,
	name TEXT NOT NULL,
	uid TEXT NOT NULL,
	contact_id INTEGER,
	rev INTEGER NOT NULL,
	deleted INTEGER NOT NULL DEFAULT 0,
	-- The vCard as the client stored it; NULL for contacts added here.
	data BLOB,
	PRIMARY KEY (user_id, name)
) WITHOUT ROWID;
CREATE UNIQUE INDEX dav_cards_uid ON dav_cards(user_id, uid) WHERE deleted = 0;
CREATE UNIQUE INDEX dav_cards_contact ON dav_cards(contact_id) WHERE contact_id IS NOT NULL;
CREATE INDEX dav_cards_rev ON dav_cards(user_id, rev);

INSERT INTO dav_cards(user_id, name, uid, contact_id, rev)
	SELECT user_id, lower(hex(randomblob(16))) || '.vcf', lower(hex(randomblob(16))), id, row_number() OVER () + 1
	FROM contacts WHERE saved = 1;
UPDATE dav_clock SET rev = max(1, COALESCE((SELECT max(rev) FROM dav_events), 1), COALESCE((SELECT max(rev) FROM dav_cards), 1));

CREATE TRIGGER dav_contact_insert AFTER INSERT ON contacts WHEN NEW.saved = 1 BEGIN
	UPDATE dav_clock SET rev = rev + 1;
	INSERT INTO dav_cards(user_id, name, uid, contact_id, rev)
		SELECT NEW.user_id, lower(hex(randomblob(16))) || '.vcf', lower(hex(randomblob(16))), NEW.id, rev FROM dav_clock;
END;
CREATE TRIGGER dav_contact_update AFTER UPDATE ON contacts
WHEN NEW.saved = 1 AND (OLD.saved = 0 OR OLD.email != NEW.email OR OLD.name != NEW.name OR OLD.phone != NEW.phone OR OLD.notes != NEW.notes)
BEGIN
	UPDATE dav_clock SET rev = rev + 1;
	INSERT INTO dav_cards(user_id, name, uid, contact_id, rev)
		SELECT NEW.user_id, lower(hex(randomblob(16))) || '.vcf', lower(hex(randomblob(16))), NEW.id, 0
		WHERE NOT EXISTS (SELECT 1 FROM dav_cards WHERE contact_id = NEW.id);
	UPDATE dav_cards SET rev = (SELECT rev FROM dav_clock) WHERE contact_id = NEW.id;
END;
CREATE TRIGGER dav_contact_delete AFTER DELETE ON contacts BEGIN
	UPDATE dav_clock SET rev = rev + 1;
	UPDATE dav_cards SET rev = (SELECT rev FROM dav_clock), deleted = 1, contact_id = NULL, data = NULL
		WHERE contact_id = OLD.id;
END;
`
