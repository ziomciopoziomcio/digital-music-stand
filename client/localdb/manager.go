package localdb

import (
	"database/sql"
	"fmt"
	"os"
	"path/filepath"

	"github.com/google/uuid"
	_ "github.com/mattn/go-sqlite3"
)

type Score struct {
	ID         string
	Title      string
	FilePath   string
	Checksum   string
	IsOwner    bool
	IsDeleted  bool
	LocalAlias string
}

func (s Score) DisplayTitle() string {
	if s.LocalAlias != "" {
		return s.LocalAlias
	}
	return s.Title
}

type SetlistItem struct {
	ScoreID     *string
	BreakMin    *int
	CustomTitle string
}

type ConcertItem struct {
	ID          string
	SortOrder   int
	ScoreID     *string
	BreakMin    *int
	ScoreName   *string
	FilePath    *string
	CustomTitle string
}

type Concert struct {
	ID         string
	Name       string
	Location   string
	StartTime  string
	Checksum   string
	IsOwner    bool
	CanEdit    bool
	IsDeleted  bool
	Items      []ConcertItem
	LocalAlias string
}

func (c Concert) DisplayName() string {
	if c.LocalAlias != "" {
		return c.LocalAlias
	}
	return c.Name
}

type Notification struct {
	ID          string
	Type        string
	ReferenceID string
	Title       string
	Body        string
	Status      string
}

type DBManager struct {
	db        *sql.DB
	scoresDir string
}

func (m *DBManager) SetScoresDir(dir string) {
	m.scoresDir = dir
}

func (m *DBManager) resolvedScoresDir() string {
	if m.scoresDir != "" {
		return m.scoresDir
	}
	return "./scores"
}

func NewDBManager(dbPath string) (*DBManager, error) {
	db, err := sql.Open("sqlite3", dbPath)
	if err != nil {
		return nil, err
	}

	query := `
	CREATE TABLE IF NOT EXISTS scores (
		id TEXT PRIMARY KEY,
		title TEXT NOT NULL,
		file_path TEXT NOT NULL,
		checksum TEXT NOT NULL DEFAULT '',
		is_owner INTEGER NOT NULL DEFAULT 1,
		is_deleted INTEGER NOT NULL DEFAULT 0
	);
	CREATE TABLE IF NOT EXISTS concerts (
		id TEXT PRIMARY KEY,
		name TEXT NOT NULL,
		location TEXT,
		start_time TEXT,
		checksum TEXT NOT NULL DEFAULT '',
		is_owner INTEGER NOT NULL DEFAULT 1,
		is_deleted INTEGER NOT NULL DEFAULT 0
	);
	CREATE TABLE IF NOT EXISTS concert_items (
		id TEXT PRIMARY KEY,
		concert_id TEXT NOT NULL,
		sort_order INTEGER NOT NULL,
		score_id TEXT,
		break_min INTEGER,
		FOREIGN KEY(concert_id) REFERENCES concerts(id) ON DELETE CASCADE,
		FOREIGN KEY(score_id) REFERENCES scores(id) ON DELETE CASCADE
	);
	CREATE TABLE IF NOT EXISTS notifications (
		id TEXT PRIMARY KEY,
		type TEXT NOT NULL,
		reference_id TEXT NOT NULL,
		title TEXT NOT NULL,
		body TEXT NOT NULL,
		status TEXT NOT NULL DEFAULT 'pending'
	);`

	if _, err := db.Exec(query); err != nil {
		return nil, fmt.Errorf("failed to create tables: %w", err)
	}

	DBM := &DBManager{db: db}
	if err := DBM.InitRecordingsTable(); err != nil {
		return nil, fmt.Errorf("failed to create recordings table: %w", err)
	}

	_, _ = db.Exec("ALTER TABLE scores ADD COLUMN local_alias TEXT NOT NULL DEFAULT ''")
	_, _ = db.Exec("ALTER TABLE concerts ADD COLUMN local_alias TEXT NOT NULL DEFAULT ''")
	_, _ = db.Exec("ALTER TABLE concerts ADD COLUMN can_edit INTEGER NOT NULL DEFAULT 0")
	_, _ = db.Exec("ALTER TABLE concert_items ADD COLUMN custom_title TEXT NOT NULL DEFAULT ''")

	return DBM, nil
}

func (m *DBManager) Close() error {
	if m.db != nil {
		return m.db.Close()
	}
	return nil
}

func (m *DBManager) GetScores() ([]Score, error) {
	rows, err := m.db.Query("SELECT id, title, file_path, checksum, is_owner, local_alias FROM scores WHERE is_deleted = 0 ORDER BY title")
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var scores []Score
	for rows.Next() {
		var s Score
		var isOwner int
		if err := rows.Scan(&s.ID, &s.Title, &s.FilePath, &s.Checksum, &isOwner, &s.LocalAlias); err != nil {
			return nil, err
		}
		s.IsOwner = isOwner == 1
		scores = append(scores, s)
	}
	return scores, nil
}

func (m *DBManager) AddScore(title, originalFilePath string) (string, error) {
	scoresDir := m.resolvedScoresDir()
	if err := os.MkdirAll(scoresDir, 0755); err != nil {
		return "", fmt.Errorf("failed to create scores directory: %w", err)
	}

	newID := uuid.New().String()
	ext := filepath.Ext(originalFilePath)
	if ext == "" {
		ext = ".pdf"
	}

	destPath := filepath.Join(scoresDir, newID+ext)
	absPath, err := filepath.Abs(destPath)
	if err != nil {
		absPath = destPath
	}

	input, err := os.ReadFile(originalFilePath)
	if err != nil {
		return "", fmt.Errorf("failed to read source score file: %w", err)
	}
	if err := os.WriteFile(absPath, input, 0644); err != nil {
		return "", fmt.Errorf("failed to copy score file locally: %w", err)
	}

	_, err = m.db.Exec("INSERT INTO scores (id, title, file_path, checksum, is_deleted) VALUES (?, ?, ?, '', 0)", newID, title, absPath)
	return newID, err
}

func (m *DBManager) UpdateScore(id string, title string) error {
	_, err := m.db.Exec("UPDATE scores SET title = ?, checksum = '' WHERE id = ?", title, id)
	return err
}

func (m *DBManager) SetScoreAlias(id string, alias string) error {
	_, err := m.db.Exec("UPDATE scores SET local_alias = ? WHERE id = ?", alias, id)
	return err
}

func (m *DBManager) MarkScoreDeleted(id string) error {
	_, err := m.db.Exec("UPDATE scores SET is_deleted = 1, checksum = '' WHERE id = ?", id)
	return err
}

func (m *DBManager) HardDeleteScore(id string) error {
	var filePath string
	_ = m.db.QueryRow("SELECT file_path FROM scores WHERE id = ?", id).Scan(&filePath)
	if filePath != "" {
		_ = os.Remove(filePath)
	}
	_, err := m.db.Exec("DELETE FROM scores WHERE id = ?", id)
	return err
}

func (m *DBManager) GetDeletedScoreIDs() ([]string, error) {
	rows, err := m.db.Query("SELECT id FROM scores WHERE is_deleted = 1")
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var ids []string
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			return nil, err
		}
		ids = append(ids, id)
	}
	return ids, nil
}

func (m *DBManager) SyncScoreFromServer(id, title, filePath, checksum string, isOwner bool) error {
	ownerVal := 0
	if isOwner {
		ownerVal = 1
	}
	_, err := m.db.Exec(`
		INSERT INTO scores (id, title, file_path, checksum, is_owner, is_deleted) 
		VALUES (?, ?, ?, ?, ?, 0)
		ON CONFLICT(id) DO UPDATE SET 
		title = excluded.title,
		file_path = excluded.file_path,
		checksum = excluded.checksum,
		is_owner = excluded.is_owner,
		is_deleted = 0`,
		id, title, filePath, checksum, ownerVal,
	)
	return err
}

func (m *DBManager) AddConcert(name, location, startTime string, setlist []SetlistItem) (string, error) {
	tx, err := m.db.Begin()
	if err != nil {
		return "", err
	}
	defer tx.Rollback()

	concertID := uuid.New().String()
	_, err = tx.Exec("INSERT INTO concerts (id, name, location, start_time, checksum, is_deleted) VALUES (?, ?, ?, ?, '', 0)", concertID, name, location, startTime)
	if err != nil {
		return "", err
	}

	for pos, item := range setlist {
		itemID := uuid.New().String()
		_, err := tx.Exec("INSERT INTO concert_items (id, concert_id, sort_order, score_id, break_min, custom_title) VALUES (?, ?, ?, ?, ?, ?)",
			itemID, concertID, pos+1, item.ScoreID, item.BreakMin, item.CustomTitle)
		if err != nil {
			return "", err
		}
	}
	return concertID, tx.Commit()
}

func (m *DBManager) UpdateConcert(id, name, location, startTime string, setlist []SetlistItem) error {
	tx, err := m.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()

	_, err = tx.Exec("UPDATE concerts SET name = ?, location = ?, start_time = ?, checksum = '' WHERE id = ?", name, location, startTime, id)
	if err != nil {
		return err
	}

	_, err = tx.Exec("DELETE FROM concert_items WHERE concert_id = ?", id)
	if err != nil {
		return err
	}

	for pos, item := range setlist {
		itemID := uuid.New().String()
		_, err := tx.Exec("INSERT INTO concert_items (id, concert_id, sort_order, score_id, break_min, custom_title) VALUES (?, ?, ?, ?, ?, ?)",
			itemID, id, pos+1, item.ScoreID, item.BreakMin, item.CustomTitle)
		if err != nil {
			return err
		}
	}
	return tx.Commit()
}

func (m *DBManager) SetConcertAlias(id string, alias string) error {
	_, err := m.db.Exec("UPDATE concerts SET local_alias = ? WHERE id = ?", alias, id)
	return err
}

func (m *DBManager) MarkConcertDeleted(id string) error {
	_, err := m.db.Exec("UPDATE concerts SET is_deleted = 1, checksum = '' WHERE id = ?", id)
	return err
}

func (m *DBManager) HardDeleteConcert(id string) error {
	_, err := m.db.Exec("DELETE FROM concerts WHERE id = ?", id)
	return err
}

func (m *DBManager) SyncConcertFromServer(concertID string, name, location, startTime, checksum string, remoteItems []ConcertItem, isOwner bool, canEdit bool) error {
	tx, err := m.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()

	ownerVal := 0
	if isOwner {
		ownerVal = 1
	}
	editVal := 0
	if canEdit {
		editVal = 1
	}

	_, err = tx.Exec(`
		INSERT INTO concerts (id, name, location, start_time, checksum, is_owner, can_edit, is_deleted) 
		VALUES (?, ?, ?, ?, ?, ?, ?, 0)
		ON CONFLICT(id) DO UPDATE SET 
		name = excluded.name, location = excluded.location, start_time = excluded.start_time, 
		checksum = excluded.checksum, is_owner = excluded.is_owner, can_edit = excluded.can_edit, is_deleted = 0`,
		concertID, name, location, startTime, checksum, ownerVal, editVal,
	)
	if err != nil {
		return err
	}

	rows, _ := tx.Query("SELECT sort_order, custom_title FROM concert_items WHERE concert_id = ? AND custom_title != ''", concertID)
	customTitles := make(map[int]string)
	if rows != nil {
		for rows.Next() {
			var order int
			var title string
			if err := rows.Scan(&order, &title); err == nil {
				customTitles[order] = title
			}
		}
		rows.Close()
	}

	_, err = tx.Exec("DELETE FROM concert_items WHERE concert_id = ?", concertID)
	if err != nil {
		return err
	}

	for _, item := range remoteItems {
		cTitle := item.CustomTitle
		if cTitle == "" {
			cTitle = customTitles[item.SortOrder]
		}
		_, err = tx.Exec(`
			INSERT INTO concert_items (id, concert_id, sort_order, score_id, break_min, custom_title) 
			VALUES (?, ?, ?, ?, ?, ?)`,
			item.ID, concertID, item.SortOrder, item.ScoreID, item.BreakMin, cTitle,
		)
		if err != nil {
			return err
		}
	}
	return tx.Commit()
}

func (m *DBManager) GetConcerts() ([]Concert, error) {
	rows, err := m.db.Query("SELECT id, name, COALESCE(location, ''), COALESCE(start_time, ''), checksum, is_owner, local_alias, can_edit FROM concerts WHERE is_deleted = 0 ORDER BY rowid DESC")
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var concerts []Concert
	for rows.Next() {
		var c Concert
		var isOwner int
		var canEdit int
		if err := rows.Scan(&c.ID, &c.Name, &c.Location, &c.StartTime, &c.Checksum, &isOwner, &c.LocalAlias, &canEdit); err != nil {
			return nil, err
		}
		c.IsOwner = isOwner == 1
		c.CanEdit = canEdit == 1

		itemRows, err := m.db.Query(`
			SELECT ci.id, ci.sort_order, ci.score_id, ci.break_min, ci.custom_title, COALESCE(NULLIF(s.local_alias, ''), s.title), s.file_path 
			FROM concert_items ci 
			LEFT JOIN scores s ON ci.score_id = s.id 
			WHERE ci.concert_id = ? 
			ORDER BY ci.sort_order ASC`, c.ID)
		if err != nil {
			return nil, err
		}
		for itemRows.Next() {
			var item ConcertItem
			var scoreTitle, filePath, customTitle sql.NullString
			if err := itemRows.Scan(&item.ID, &item.SortOrder, &item.ScoreID, &item.BreakMin, &customTitle, &scoreTitle, &filePath); err != nil {
				itemRows.Close()
				return nil, err
			}
			if scoreTitle.Valid {
				item.ScoreName = &scoreTitle.String
			}
			if filePath.Valid {
				item.FilePath = &filePath.String
			}
			if customTitle.Valid && customTitle.String != "" {
				item.CustomTitle = customTitle.String
			}
			c.Items = append(c.Items, item)
		}
		itemRows.Close()
		concerts = append(concerts, c)
	}
	return concerts, nil
}

func (m *DBManager) GetDeletedConcertIDs() ([]string, error) {
	rows, err := m.db.Query("SELECT id FROM concerts WHERE is_deleted = 1")
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var ids []string
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			return nil, err
		}
		ids = append(ids, id)
	}
	return ids, nil
}

func (m *DBManager) GetPendingNotifications() ([]Notification, error) {
	rows, err := m.db.Query("SELECT id, type, reference_id, title, body, status FROM notifications WHERE status = 'pending' ORDER BY rowid DESC")
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var notifs []Notification
	for rows.Next() {
		var n Notification
		if err := rows.Scan(&n.ID, &n.Type, &n.ReferenceID, &n.Title, &n.Body, &n.Status); err != nil {
			return nil, err
		}
		notifs = append(notifs, n)
	}
	return notifs, nil
}

func (m *DBManager) SyncNotificationFromServer(id, notifType, refID, title, body string) error {
	_, err := m.db.Exec(`
		INSERT INTO notifications (id, type, reference_id, title, body, status) 
		VALUES (?, ?, ?, ?, ?, 'pending')
		ON CONFLICT(id) DO NOTHING`,
		id, notifType, refID, title, body,
	)
	return err
}

func (m *DBManager) ResolveNotification(id, newStatus string) error {
	_, err := m.db.Exec("UPDATE notifications SET status = ? WHERE id = ?", newStatus, id)
	return err
}

func (m *DBManager) GetScoreFilePath(id string) (string, error) {
	var filePath string
	err := m.db.QueryRow("SELECT file_path FROM scores WHERE id = ?", id).Scan(&filePath)
	return filePath, err
}

func (m *DBManager) UpdateConcertChecksum(id string, checksum string) error {
	_, err := m.db.Exec("UPDATE concerts SET checksum = ? WHERE id = ?", checksum, id)
	return err
}
