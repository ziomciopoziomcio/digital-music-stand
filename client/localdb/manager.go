package localdb

import (
	"database/sql"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"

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
	Folder     string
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

func sqliteDSNWithForeignKeys(dbPath string) string {
	if strings.Contains(dbPath, "_foreign_keys=") || strings.Contains(dbPath, "_fk=") {
		return dbPath
	}
	if strings.Contains(dbPath, "?") {
		return dbPath + "&_foreign_keys=on"
	}
	return dbPath + "?_foreign_keys=on"
}

func migrateConcertItemsForeignKeys(db *sql.DB) error {
	rows, err := db.Query("PRAGMA foreign_key_list(concert_items)")
	if err != nil {
		return fmt.Errorf("failed to inspect concert_items foreign keys: %w", err)
	}
	hasScoreFK := false
	for rows.Next() {
		var id, seq int
		var table, from, to, onUpdate, onDelete, match string
		if err := rows.Scan(&id, &seq, &table, &from, &to, &onUpdate, &onDelete, &match); err != nil {
			rows.Close()
			return fmt.Errorf("failed to scan concert_items foreign keys: %w", err)
		}
		if table == "scores" {
			hasScoreFK = true
		}
	}
	if err := rows.Err(); err != nil {
		rows.Close()
		return err
	}
	rows.Close()

	if !hasScoreFK {
		return nil
	}

	tx, err := db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()

	_, err = tx.Exec(`
		CREATE TABLE concert_items_new (
			id TEXT PRIMARY KEY,
			concert_id TEXT NOT NULL,
			sort_order INTEGER NOT NULL,
			score_id TEXT,
			break_min INTEGER,
			custom_title TEXT NOT NULL DEFAULT '',
			FOREIGN KEY(concert_id) REFERENCES concerts(id) ON DELETE CASCADE
		);
		INSERT INTO concert_items_new (id, concert_id, sort_order, score_id, break_min, custom_title)
		SELECT id, concert_id, sort_order, score_id, break_min, custom_title FROM concert_items;
		DROP TABLE concert_items;
		ALTER TABLE concert_items_new RENAME TO concert_items;
	`)
	if err != nil {
		return fmt.Errorf("failed to migrate concert_items foreign keys: %w", err)
	}

	return tx.Commit()
}

func NewDBManager(dbPath string) (*DBManager, error) {
	db, err := sql.Open("sqlite3", sqliteDSNWithForeignKeys(dbPath))
	if err != nil {
		return nil, err
	}

	if _, err := db.Exec("PRAGMA foreign_keys = ON"); err != nil {
		_ = db.Close()
		return nil, fmt.Errorf("failed to enable foreign keys: %w", err)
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
		FOREIGN KEY(concert_id) REFERENCES concerts(id) ON DELETE CASCADE
	);
	CREATE TABLE IF NOT EXISTS notifications (
		id TEXT PRIMARY KEY,
		type TEXT NOT NULL,
		reference_id TEXT NOT NULL,
		title TEXT NOT NULL,
		body TEXT NOT NULL,
		status TEXT NOT NULL DEFAULT 'pending'
	);
	CREATE TABLE IF NOT EXISTS score_folders (
		path TEXT PRIMARY KEY
	);`

	if _, err := db.Exec(query); err != nil {
		_ = db.Close()
		return nil, fmt.Errorf("failed to create tables: %w", err)
	}

	DBM := &DBManager{db: db}
	if err := DBM.InitRecordingsTable(); err != nil {
		_ = db.Close()
		return nil, fmt.Errorf("failed to create recordings table: %w", err)
	}

	_, _ = db.Exec("ALTER TABLE scores ADD COLUMN local_alias TEXT NOT NULL DEFAULT ''")
	_, _ = db.Exec("ALTER TABLE scores ADD COLUMN folder TEXT NOT NULL DEFAULT ''")
	_, _ = db.Exec("ALTER TABLE concerts ADD COLUMN local_alias TEXT NOT NULL DEFAULT ''")
	_, _ = db.Exec("ALTER TABLE concerts ADD COLUMN can_edit INTEGER NOT NULL DEFAULT 0")
	_, _ = db.Exec("ALTER TABLE concert_items ADD COLUMN custom_title TEXT NOT NULL DEFAULT ''")

	if err := migrateConcertItemsForeignKeys(db); err != nil {
		_ = db.Close()
		return nil, err
	}

	return DBM, nil
}

func (m *DBManager) Close() error {
	if m.db != nil {
		return m.db.Close()
	}
	return nil
}

// NormalizeFolderPath cleans slashes, trims whitespace, and strips dot segments.
func NormalizeFolderPath(raw string) string {
	cleaned := strings.ReplaceAll(raw, "\\", "/")
	parts := strings.Split(cleaned, "/")
	out := make([]string, 0, len(parts))
	for _, seg := range parts {
		seg = strings.TrimSpace(seg)
		if seg == "" || seg == "." || seg == ".." {
			continue
		}
		out = append(out, seg)
	}
	return strings.Join(out, "/")
}

// ParentFolder returns the parent path of a normalized folder path, or "" for root-level folders.
func ParentFolder(path string) string {
	norm := NormalizeFolderPath(path)
	idx := strings.LastIndex(norm, "/")
	if idx < 0 {
		return ""
	}
	return norm[:idx]
}

// ChildFolders returns sorted direct child folder paths under parent.
func ChildFolders(allFolders []string, parent string) []string {
	parentNorm := NormalizeFolderPath(parent)
	prefix := ""
	if parentNorm != "" {
		prefix = parentNorm + "/"
	}

	seen := make(map[string]bool)
	for _, f := range allFolders {
		norm := NormalizeFolderPath(f)
		if norm == "" {
			continue
		}
		if prefix != "" && !strings.HasPrefix(norm, prefix) {
			continue
		}
		rem := strings.TrimPrefix(norm, prefix)
		if rem == "" {
			continue
		}
		seg := rem
		if idx := strings.Index(rem, "/"); idx >= 0 {
			seg = rem[:idx]
		}
		childPath := seg
		if prefix != "" {
			childPath = prefix + seg
		}
		seen[childPath] = true
	}

	children := make([]string, 0, len(seen))
	for child := range seen {
		children = append(children, child)
	}
	sort.Strings(children)
	return children
}

func (m *DBManager) GetScores() ([]Score, error) {
	rows, err := m.db.Query("SELECT id, title, file_path, checksum, is_owner, local_alias, folder FROM scores WHERE is_deleted = 0 ORDER BY title")
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var scores []Score
	for rows.Next() {
		var s Score
		var isOwner int
		if err := rows.Scan(&s.ID, &s.Title, &s.FilePath, &s.Checksum, &isOwner, &s.LocalAlias, &s.Folder); err != nil {
			return nil, err
		}
		s.IsOwner = isOwner == 1
		s.Folder = NormalizeFolderPath(s.Folder)
		scores = append(scores, s)
	}
	return scores, nil
}

func (m *DBManager) CreateFolder(path string) error {
	norm := NormalizeFolderPath(path)
	if norm == "" {
		return fmt.Errorf("folder name cannot be empty")
	}
	segs := strings.Split(norm, "/")
	for i := 1; i <= len(segs); i++ {
		prefix := strings.Join(segs[:i], "/")
		if _, err := m.db.Exec("INSERT OR IGNORE INTO score_folders (path) VALUES (?)", prefix); err != nil {
			return err
		}
	}
	return nil
}

func (m *DBManager) GetFolders() ([]string, error) {
	seen := make(map[string]bool)
	addWithAncestors := func(raw string) {
		norm := NormalizeFolderPath(raw)
		if norm == "" {
			return
		}
		segs := strings.Split(norm, "/")
		for i := 1; i <= len(segs); i++ {
			seen[strings.Join(segs[:i], "/")] = true
		}
	}

	rows, err := m.db.Query("SELECT path FROM score_folders")
	if err != nil {
		return nil, err
	}
	for rows.Next() {
		var p string
		if err := rows.Scan(&p); err != nil {
			rows.Close()
			return nil, err
		}
		addWithAncestors(p)
	}
	rows.Close()

	scoreRows, err := m.db.Query("SELECT DISTINCT folder FROM scores WHERE is_deleted = 0 AND folder != ''")
	if err != nil {
		return nil, err
	}
	for scoreRows.Next() {
		var p string
		if err := scoreRows.Scan(&p); err != nil {
			scoreRows.Close()
			return nil, err
		}
		addWithAncestors(p)
	}
	scoreRows.Close()

	folders := make([]string, 0, len(seen))
	for p := range seen {
		folders = append(folders, p)
	}
	sort.Strings(folders)
	return folders, nil
}

func (m *DBManager) RenameFolder(oldPath, newName string) error {
	oldNorm := NormalizeFolderPath(oldPath)
	if oldNorm == "" {
		return fmt.Errorf("folder path cannot be empty")
	}
	cleanName := strings.TrimSpace(newName)
	if cleanName == "" || cleanName == "." || cleanName == ".." || strings.ContainsAny(cleanName, "/\\") {
		return fmt.Errorf("invalid folder name")
	}

	parent := ParentFolder(oldNorm)
	newNorm := cleanName
	if parent != "" {
		newNorm = parent + "/" + cleanName
	}
	if newNorm == oldNorm {
		return nil
	}

	existing, err := m.GetFolders()
	if err != nil {
		return err
	}
	for _, f := range existing {
		if f == newNorm {
			return fmt.Errorf("folder %q already exists", newNorm)
		}
	}

	tx, err := m.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()

	for _, f := range existing {
		if f == oldNorm {
			if _, err := tx.Exec("UPDATE score_folders SET path = ? WHERE path = ?", newNorm, oldNorm); err != nil {
				return err
			}
			if _, err := tx.Exec("INSERT OR IGNORE INTO score_folders (path) VALUES (?)", newNorm); err != nil {
				return err
			}
		} else if strings.HasPrefix(f, oldNorm+"/") {
			updated := newNorm + strings.TrimPrefix(f, oldNorm)
			if _, err := tx.Exec("UPDATE score_folders SET path = ? WHERE path = ?", updated, f); err != nil {
				return err
			}
		}
	}

	if _, err := tx.Exec("UPDATE scores SET folder = ? WHERE folder = ?", newNorm, oldNorm); err != nil {
		return err
	}

	var scoreFolders []string
	rows, err := tx.Query("SELECT DISTINCT folder FROM scores WHERE folder LIKE ?", oldNorm+"/%")
	if err != nil {
		return err
	}
	for rows.Next() {
		var sf string
		if err := rows.Scan(&sf); err != nil {
			rows.Close()
			return err
		}
		scoreFolders = append(scoreFolders, sf)
	}
	rows.Close()

	for _, sf := range scoreFolders {
		updated := newNorm + strings.TrimPrefix(sf, oldNorm)
		if _, err := tx.Exec("UPDATE scores SET folder = ? WHERE folder = ?", updated, sf); err != nil {
			return err
		}
	}

	return tx.Commit()
}

func (m *DBManager) DeleteFolder(path string) error {
	norm := NormalizeFolderPath(path)
	if norm == "" {
		return fmt.Errorf("cannot delete root folder")
	}

	parent := ParentFolder(norm)
	reparentPrefix := ""
	if parent != "" {
		reparentPrefix = parent + "/"
	}

	allFolders, err := m.GetFolders()
	if err != nil {
		return err
	}

	tx, err := m.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()

	if _, err := tx.Exec("UPDATE scores SET folder = ? WHERE folder = ?", parent, norm); err != nil {
		return err
	}
	if _, err := tx.Exec("DELETE FROM score_folders WHERE path = ?", norm); err != nil {
		return err
	}

	descPrefix := norm + "/"
	for _, f := range allFolders {
		if strings.HasPrefix(f, descPrefix) {
			rest := strings.TrimPrefix(f, descPrefix)
			updated := reparentPrefix + rest
			if _, err := tx.Exec("UPDATE scores SET folder = ? WHERE folder = ?", updated, f); err != nil {
				return err
			}
			if _, err := tx.Exec("UPDATE score_folders SET path = ? WHERE path = ?", updated, f); err != nil {
				return err
			}
		}
	}

	return tx.Commit()
}

func (m *DBManager) MoveScoreToFolder(scoreID, folder string) error {
	norm := NormalizeFolderPath(folder)
	if norm != "" {
		if err := m.CreateFolder(norm); err != nil {
			return err
		}
	}
	_, err := m.db.Exec("UPDATE scores SET folder = ? WHERE id = ?", norm, scoreID)
	return err
}

func (m *DBManager) AddScore(title, originalFilePath string) (string, error) {
	return m.AddScoreInFolder(title, originalFilePath, "")
}

func (m *DBManager) AddScoreInFolder(title, originalFilePath, folder string) (string, error) {
	folderNorm := NormalizeFolderPath(folder)
	if folderNorm != "" {
		_ = m.CreateFolder(folderNorm)
	}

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

	_, err = m.db.Exec("INSERT INTO scores (id, title, file_path, checksum, is_deleted, folder) VALUES (?, ?, ?, '', 0, ?)", newID, title, absPath, folderNorm)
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
