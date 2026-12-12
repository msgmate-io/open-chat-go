package database

import (
	"encoding/json"
	"fmt"
	"strings"
	"time"

	"backend/logging"

	"gorm.io/gorm"
)

type Migration interface {
	Migrate(*gorm.DB) error
}

type TableMigration struct {
	Model interface{}
}

func (t TableMigration) Migrate(db *gorm.DB) error {
	return db.AutoMigrate(t.Model)
}

type FunctionMigration struct {
	Name string
	Run  func(*gorm.DB) error
}

func (m FunctionMigration) Migrate(db *gorm.DB) error {
	if m.Run == nil {
		return nil
	}
	return m.Run(db)
}

type ChatAndMessageMigration struct{}

type TempChat struct {
	Model
	User1Id         uint   `gorm:"index"`
	User2Id         uint   `gorm:"index"`
	User1           User   `gorm:"foreignKey:User1Id;references:ID;constraint:OnUpdate:CASCADE,OnDelete:NO ACTION;"`
	User2           User   `gorm:"foreignKey:User2Id;references:ID;constraint:OnUpdate:CASCADE,OnDelete:NO ACTION;"`
	LatestMessageId *uint  `gorm:"index"`
	SharedConfigId  *uint  `gorm:"index"`
	ChatType        string `gorm:"default:'conversation'"`
}

func (TempChat) TableName() string {
	return "chats"
}

type TempSharedConfig struct {
	Model
	ChatId     uint            `gorm:"index"`
	ConfigData json.RawMessage `gorm:"type:jsonb"`
}

func (TempSharedConfig) TableName() string {
	return "shared_chat_configs"
}

type TempMessage struct {
	Model
	ReadAt     *time.Time `gorm:"default:null"`
	SenderId   uint       `gorm:"index"`
	ReceiverId uint       `gorm:"index"`
	DataType   string     `gorm:"default:'text'"`
	ChatId     uint       `gorm:"index"`
	Content    *[]byte
	Text       *string
}

func (TempMessage) TableName() string {
	return "messages"
}

func (c ChatAndMessageMigration) Migrate(db *gorm.DB) error {
	if !db.Migrator().HasTable("chats") {
		if err := db.Set("gorm:table_options", "").Migrator().CreateTable(&TempChat{}); err != nil {
			return fmt.Errorf("failed to create chat table: %v", err)
		}
		logging.Infof("Chat table created")
	} else {
		// Check if ChatType column exists, add it if not
		if !db.Migrator().HasColumn(&Chat{}, "chat_type") {
			if err := db.Migrator().AddColumn(&Chat{}, "chat_type"); err != nil {
				return fmt.Errorf("failed to add chat_type column: %v", err)
			}
			// Set default value for existing rows
			if err := db.Exec("UPDATE chats SET chat_type = 'conversation' WHERE chat_type IS NULL").Error; err != nil {
				return fmt.Errorf("failed to set default chat_type for existing rows: %v", err)
			}
			logging.Infof("Added chat_type column to chats table")
		}
	}

	if !db.Migrator().HasTable("shared_chat_configs") {
		if err := db.Set("gorm:table_options", "").Migrator().CreateTable(&TempSharedConfig{}); err != nil {
			return fmt.Errorf("failed to create shared chat config table: %v", err)
		}
		logging.Infof("SharedChatConfig table created")
	}

	if !db.Migrator().HasTable("messages") {
		if err := db.Set("gorm:table_options", "").Migrator().CreateTable(&TempMessage{}); err != nil {
			return fmt.Errorf("failed to create message table: %v", err)
		}
		logging.Infof("Message table created")
	}

	if err := db.AutoMigrate(&Message{}); err != nil {
		return fmt.Errorf("failed to add constraints to message: %v", err)
	}

	if err := db.AutoMigrate(&SharedChatConfig{}); err != nil {
		return fmt.Errorf("failed to add constraints to shared chat config: %v", err)
	}

	if err := db.AutoMigrate(&Chat{}); err != nil {
		return fmt.Errorf("failed to add constraints to chat: %v", err)
	}

	return nil
}

// NormalizeMessageMetaDataMigration normalizes legacy messages.meta_data rows
// that were stored as TEXT instead of BLOB. On newer Go versions
// json.RawMessage (jsontext.Value) can only be scanned from []byte, so a
// single TEXT row would otherwise break message listing, interaction status
// and latest-message preloads for the whole chat. The tolerant JSONRaw type
// already reads both, but normalizing keeps storage consistent and every write
// is persisted as BLOB.
type NormalizeMessageMetaDataMigration struct{}

func (NormalizeMessageMetaDataMigration) Migrate(db *gorm.DB) error {
	if db == nil || !db.Migrator().HasTable("messages") {
		return nil
	}
	switch db.Dialector.Name() {
	case "sqlite":
		return db.Exec("UPDATE messages SET meta_data = CAST(meta_data AS BLOB) WHERE meta_data IS NOT NULL AND typeof(meta_data) = 'text'").Error
	default:
		// JSONB columns (eg. postgres) cannot hold text-typed values, so there
		// is nothing to normalize.
		return nil
	}
}

type FileUploadMigration struct{}

func (FileUploadMigration) Migrate(db *gorm.DB) error {
	db.SetupJoinTable(&UploadedFile{}, "SharedWith", &FileAccess{})
	return db.AutoMigrate(&UploadedFile{}, &FileAccess{})
}

type GrantDefaultPermissionsMigration struct{}

func (GrantDefaultPermissionsMigration) Migrate(db *gorm.DB) error {
	var users []User
	if err := db.Find(&users).Error; err != nil {
		return err
	}
	for _, user := range users {
		if err := EnsurePermission(db, user.ID, PermissionCreateAPITokens); err != nil {
			return err
		}
		if err := EnsurePermission(db, user.ID, PermissionCreateBots); err != nil {
			return err
		}
		if err := EnsureDefaultAccessTokenForUser(db, user.ID); err != nil {
			return err
		}
	}
	return nil
}

type BackfillUsernamesMigration struct{}

func (BackfillUsernamesMigration) Migrate(db *gorm.DB) error {
	if db == nil {
		return nil
	}
	if !db.Migrator().HasTable("users") || !db.Migrator().HasColumn(&User{}, "username") {
		return nil
	}
	users := []User{}
	if err := db.Where("username IS NULL OR username = ''").Find(&users).Error; err != nil {
		return err
	}
	for _, user := range users {
		candidate := strings.TrimSpace(user.Email)
		if candidate == "" {
			generated, err := EnsureUniqueRandomUsername(db)
			if err != nil {
				return err
			}
			candidate = generated
		}
		if err := db.Model(&User{}).Where("id = ?", user.ID).Update("username", candidate).Error; err != nil {
			return err
		}
	}
	return nil
}

type BackfillBotRuntimeOwnersMigration struct{}

func (BackfillBotRuntimeOwnersMigration) Migrate(db *gorm.DB) error {
	if db == nil {
		return nil
	}
	if !db.Migrator().HasTable("bot_runtime_configs") || !db.Migrator().HasTable("bot_runtime_owners") {
		return nil
	}

	type runtimeOwnerRow struct {
		ID          uint
		OwnerUserId uint
	}
	rows := []runtimeOwnerRow{}
	if err := db.Model(&BotRuntimeConfig{}).Select("id", "owner_user_id").Find(&rows).Error; err != nil {
		return err
	}

	for _, row := range rows {
		if row.ID == 0 || row.OwnerUserId == 0 {
			continue
		}
		// Re-ensure through the upsert helper: the config bootstrap soft-deletes
		// a transferred owner's grant, and a plain FirstOrCreate would then
		// collide with idx_bot_runtime_owner and abort the migration pass
		// (ci#1154's 23505 crash-loop shape).
		if err := EnsureBotRuntimeOwner(db, row.ID, row.OwnerUserId); err != nil {
			return err
		}
	}

	return nil
}

var Tabels []interface{} = []interface{}{
	&User{},
	&TwoFactorRecoveryCode{},
	&Session{},
	&PublicProfile{},
	&Contact{},
	&Chat{},
	&SharedChatConfig{},
	&ChatSettings{},
	&SharedChatInstance{},
	&ChatPin{},
	&Message{},
	&MessageToolCallDetail{},
	&StreamingMessage{},
	&UploadedFile{},
	&FileAccess{},
	&TaskResult{},
	&ModelConfig{},
	&BotRuntimeConfig{},
	&BotRuntimeOwner{},
	&MobileAPIResponseCache{},
	&Permission{},
	&AccessToken{},
	&IntegrationAccess{},
	&ActionTaskDismissal{},
	&ProductLandingPageConfig{},
	&ProductLandingPageVariant{},
	&WorkspaceLease{},
	&EventClaim{},
	&UserIdentity{},
}

var Migrations []Migration = []Migration{
	TableMigration{&User{}},
	BackfillUsernamesMigration{},
	TableMigration{&TwoFactorRecoveryCode{}},
	TableMigration{&Session{}},
	TableMigration{&PublicProfile{}},
	TableMigration{&Contact{}},
	ChatAndMessageMigration{}, // Migrates: 'Chat', 'SharedChatConfig', 'Message'
	NormalizeMessageMetaDataMigration{},
	// Tool-call arguments/results move off the hot messages row (ci#1283).
	MessageToolCallDetailMigration{},
	TableMigration{&StreamingMessage{}},
	// Append-only live-streaming deltas (ci#1282); compacted into the snapshot
	// row every checkpoint window and then deleted, so the table stays bounded.
	TableMigration{&StreamDelta{}},
	TableMigration{&ChatSettings{}},
	TableMigration{&SharedChatInstance{}},
	TableMigration{&ChatPin{}},
	FileUploadMigration{},
	TableMigration{&ToolInitData{}},
	TableMigration{&TaskResult{}},
	TableMigration{&ModelConfig{}},
	TableMigration{&BotRuntimeConfig{}},
	TableMigration{&BotRuntimeOwner{}},
	TableMigration{&MobileAPIResponseCache{}},
	BackfillBotRuntimeOwnersMigration{},
	TableMigration{&Permission{}},
	TableMigration{&AccessToken{}},
	TableMigration{&IntegrationAccess{}},
	TableMigration{&ActionTaskDismissal{}},
	TableMigration{&ProductLandingPageConfig{}},
	SeedProductLandingPageConfigsMigration{},
	TableMigration{&ProductLandingPageVariant{}},
	SeedProductLandingPageVariantsMigration{},
	TableMigration{&WorkspaceLease{}},
	TableMigration{&EventClaim{}},
	// UserIdentity persists `(issuer, subject) -> user_id` so an external
	// identity is resolved by link instead of by username/email heuristics
	// (ci#1111).
	TableMigration{&UserIdentity{}},
	GrantDefaultPermissionsMigration{},
	// IndexMigration runs last so every table it indexes exists, and is
	// idempotent (CREATE INDEX IF NOT EXISTS) for repeated boots (ci#850).
	IndexMigration{},
	// VacuumTuningMigration applies Postgres autovacuum storage parameters to
	// the write-hot tables (no-op on SQLite).
	VacuumTuningMigration{},
}

func RegisterExternalModels(models ...interface{}) {
	for _, model := range models {
		if model == nil {
			continue
		}
		Tabels = append(Tabels, model)
		Migrations = append(Migrations, TableMigration{Model: model})
	}
}

func RegisterExternalMigrations(migrations ...FunctionMigration) {
	for _, migration := range migrations {
		if migration.Run == nil {
			continue
		}
		Migrations = append(Migrations, migration)
	}
}
