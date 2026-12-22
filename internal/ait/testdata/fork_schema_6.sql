PRAGMA foreign_keys=OFF;
BEGIN TRANSACTION;
CREATE TABLE flush_history (
					id INTEGER PRIMARY KEY AUTOINCREMENT,
					summary TEXT NOT NULL DEFAULT '',
					flushed_at TEXT NOT NULL
				);
INSERT INTO "flush_history" VALUES(1,'first batch','2026-12-22T23:27:04Z');
CREATE TABLE flush_history_items (
					id INTEGER PRIMARY KEY AUTOINCREMENT,
					flush_id INTEGER NOT NULL,
					public_id TEXT NOT NULL,
					type TEXT NOT NULL,
					title TEXT NOT NULL,
					priority TEXT NOT NULL,
					parent_public_id TEXT,
					close_reason TEXT NOT NULL DEFAULT '',
					FOREIGN KEY (flush_id) REFERENCES flush_history(id) ON DELETE CASCADE
				);
INSERT INTO "flush_history_items" VALUES(1,1,'old-HOVtl','epic','Flushed tree','P2',NULL,'');
INSERT INTO "flush_history_items" VALUES(2,1,'old-HOVtl.1','task','Flushed child','P2','old-HOVtl','');
CREATE TABLE issue_dependencies (
					blocked_id INTEGER NOT NULL,
					blocker_id INTEGER NOT NULL,
					created_at TEXT NOT NULL,
					PRIMARY KEY (blocked_id, blocker_id),
					FOREIGN KEY (blocked_id) REFERENCES issues(id) ON DELETE CASCADE,
					FOREIGN KEY (blocker_id) REFERENCES issues(id) ON DELETE CASCADE
				);
INSERT INTO "issue_dependencies" VALUES(4,3,'2026-12-22T23:27:04Z');
INSERT INTO "issue_dependencies" VALUES(6,4,'2026-12-22T23:27:04Z');
CREATE TABLE issue_notes (
					id TEXT PRIMARY KEY,
					issue_id INTEGER NOT NULL,
					body TEXT NOT NULL,
					created_at TEXT NOT NULL,
					FOREIGN KEY (issue_id) REFERENCES issues(id) ON DELETE CASCADE
				);
INSERT INTO "issue_notes" VALUES('2f1e98580a66',3,'see old-UkLWZ.1.2','2026-12-22T23:27:04Z');
INSERT INTO "issue_notes" VALUES('260667df19f2',3,'ghi chú thứ hai','2026-12-22T23:27:04Z');
INSERT INTO "issue_notes" VALUES('a1b6b84a07df',7,'Closed: done early','2026-12-22T23:27:04Z');
CREATE TABLE issues (
					id INTEGER PRIMARY KEY AUTOINCREMENT,
					legacy_id TEXT UNIQUE,
					public_id TEXT UNIQUE,
					type TEXT NOT NULL CHECK (type IN ('task', 'epic', 'initiative')),
					title TEXT NOT NULL,
					description TEXT NOT NULL DEFAULT '',
					status TEXT NOT NULL CHECK (status IN ('open', 'in_progress', 'closed', 'cancelled')),
					parent_id INTEGER NULL,
					priority TEXT NOT NULL DEFAULT 'P2' CHECK (priority IN ('P0', 'P1', 'P2', 'P3', 'P4')),
					created_at TEXT NOT NULL,
					updated_at TEXT NOT NULL,
					closed_at TEXT NULL,
					claimed_by TEXT NULL,
					claimed_at TEXT NULL, last_child_suffix INTEGER NOT NULL DEFAULT 0,
					FOREIGN KEY (parent_id) REFERENCES issues(id)
				);
INSERT INTO "issues" VALUES(1,NULL,'demo-UkLWZ','initiative','Sáng kiến lớn','# Heading

line "quoted"','open',NULL,'P2','2026-12-22T23:27:03Z','2026-12-22T23:27:03Z',NULL,NULL,NULL,1);
INSERT INTO "issues" VALUES(2,NULL,'demo-UkLWZ.1','epic','Epic one','','open',1,'P2','2026-12-22T23:27:03Z','2026-12-22T23:27:03Z',NULL,NULL,NULL,6);
INSERT INTO "issues" VALUES(3,NULL,'demo-UkLWZ.1.1','task','Task 1','','open',2,'P1','2026-12-22T23:27:04Z','2026-12-22T23:27:04Z',NULL,'agent-a','2026-12-22T23:27:04Z',0);
INSERT INTO "issues" VALUES(4,NULL,'demo-UkLWZ.1.2','task','Task 2','','in_progress',2,'P2','2026-12-22T23:27:04Z','2026-12-22T23:27:04Z',NULL,'agent-b','2026-12-22T23:27:04Z',3);
INSERT INTO "issues" VALUES(6,NULL,'demo-UkLWZ.1.4','task','Task 4','','open',2,'P4','2026-12-22T23:27:04Z','2026-12-22T23:27:04Z',NULL,NULL,NULL,0);
INSERT INTO "issues" VALUES(7,NULL,'demo-UkLWZ.1.5','task','Task 5','','closed',2,'P0','2026-12-22T23:27:04Z','2026-12-22T23:27:04Z','2026-12-22T23:27:04Z',NULL,NULL,0);
INSERT INTO "issues" VALUES(9,NULL,'demo-UkLWZ.1.2.1','task','Subtask 1','','open',4,'P2','2026-12-22T23:27:04Z','2026-12-22T23:27:04Z',NULL,NULL,NULL,0);
INSERT INTO "issues" VALUES(10,NULL,'demo-UkLWZ.1.2.2','task','Subtask 2','','open',4,'P2','2026-12-22T23:27:04Z','2026-12-22T23:27:04Z',NULL,NULL,NULL,0);
INSERT INTO "issues" VALUES(12,NULL,'demo-vEmzD','epic','Has one child','','open',NULL,'P2','2026-12-22T23:27:04Z','2026-12-22T23:27:04Z',NULL,NULL,NULL,2);
INSERT INTO "issues" VALUES(16,NULL,'demo-s18ja','epic','Closed tree','','closed',NULL,'P2','2026-12-22T23:27:04Z','2026-12-22T23:27:04Z','2026-12-22T23:27:04Z',NULL,NULL,1);
INSERT INTO "issues" VALUES(17,NULL,'demo-s18ja.1','task','Closed child','','closed',16,'P2','2026-12-22T23:27:04Z','2026-12-22T23:27:04Z','2026-12-22T23:27:04Z',NULL,NULL,0);
INSERT INTO "issues" VALUES(18,NULL,'demo-ROeNh','task','Cancelled root','','cancelled',NULL,'P2','2026-12-22T23:27:04Z','2026-12-22T23:27:04Z',NULL,NULL,NULL,0);
INSERT INTO "issues" VALUES(19,NULL,'demo-vEmzD.2','task','After re-key','','open',12,'P2','2026-12-22T23:27:04Z','2026-12-22T23:27:04Z',NULL,NULL,NULL,0);
CREATE TABLE project_config (
					id INTEGER PRIMARY KEY CHECK (id = 1),
					prefix TEXT NOT NULL,
					updated_at TEXT NOT NULL
				);
INSERT INTO "project_config" VALUES(1,'demo','2026-12-22T23:27:04Z');
CREATE TABLE schema_version (
			id INTEGER PRIMARY KEY CHECK (id = 1),
			version INTEGER NOT NULL,
			updated_at TEXT NOT NULL
		);
INSERT INTO "schema_version" VALUES(1,6,'2026-12-22T23:27:03Z');
CREATE UNIQUE INDEX idx_issues_public_id ON issues(public_id);
CREATE UNIQUE INDEX idx_issues_legacy_id ON issues(legacy_id) WHERE legacy_id IS NOT NULL;
CREATE INDEX idx_issues_status ON issues(status);
CREATE INDEX idx_issues_parent_id ON issues(parent_id);
CREATE INDEX idx_issue_dependencies_blocker_id ON issue_dependencies(blocker_id);
CREATE INDEX idx_issue_notes_issue_id ON issue_notes(issue_id);
CREATE INDEX idx_flush_history_items_flush_id ON flush_history_items(flush_id);
CREATE VIEW issues_v2 AS SELECT 'reserved: already upgraded' AS note;
CREATE TRIGGER issue_id_counted AFTER UPDATE OF public_id ON issues
				 WHEN NEW.public_id != '' AND NEW.parent_id IS NOT NULL
				 BEGIN
					UPDATE issues SET last_child_suffix = MAX(last_child_suffix, CAST(substr(NEW.public_id, length(rtrim(NEW.public_id, '0123456789')) + 1) AS INTEGER)) WHERE id = NEW.parent_id;
				 END;
CREATE TRIGGER issue_id_not_reissued BEFORE UPDATE OF public_id ON issues
				 WHEN COALESCE(OLD.public_id, '') = ''
				  AND CAST(substr(NEW.public_id, length(rtrim(NEW.public_id, '0123456789')) + 1) AS INTEGER) <= (SELECT last_child_suffix FROM issues WHERE id = NEW.parent_id) BEGIN SELECT RAISE(ABORT, 'this database needs a newer ait: this version would change or reuse existing issue IDs, so the command was stopped. Run "ait self-update" or install the current release, then retry'); END;
CREATE TRIGGER issue_id_permanent BEFORE UPDATE OF public_id ON issues
				 WHEN OLD.public_id != '' AND NEW.public_id IS NOT OLD.public_id BEGIN SELECT RAISE(ABORT, 'this database needs a newer ait: this version would change or reuse existing issue IDs, so the command was stopped. Run "ait self-update" or install the current release, then retry'); END;
CREATE TRIGGER project_prefix_guarded BEFORE UPDATE OF prefix ON project_config
				 WHEN NEW.prefix IS NOT OLD.prefix BEGIN SELECT RAISE(ABORT, 'this database needs a newer ait: this version would change or reuse existing issue IDs, so the command was stopped. Run "ait self-update" or install the current release, then retry'); END;
DELETE FROM sqlite_sequence;
INSERT INTO sqlite_sequence VALUES('issues',19);
INSERT INTO sqlite_sequence VALUES('flush_history',1);
INSERT INTO sqlite_sequence VALUES('flush_history_items',2);
COMMIT;
