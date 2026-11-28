package models

import (
	"crypto/rand"
	"time"

	"gorm.io/gorm"
)

// Note represents a note in the database
type Note struct {
	ID                 string      `gorm:"column:id;primaryKey"`
	Content            string      `gorm:"column:content;type:text"`
	CreatedAt          time.Time   `gorm:"column:createdAt"`
	UpdatedAt          time.Time   `gorm:"column:updatedAt"`
	UserID             string      `gorm:"column:userId;index"`
	ExternalID         *string     `gorm:"column:externalId;index"`   // Notion page ID
	NotionUUID         *string     `gorm:"column:notionUuid;index"`   // Notion post UUID (stored in ID property)
	LastSyncedToNotion *time.Time  `gorm:"column:lastSyncedToNotion"` // When this note was last pushed to Notion
	AITaggedAt         *time.Time  `gorm:"column:aiTaggedAt"`
	Tags               []Tag       `gorm:"many2many:NoteTag;foreignKey:ID;joinForeignKey:noteId;References:ID;joinReferences:tagId"`
	Images             []NoteImage `gorm:"foreignKey:NoteID"`
	Audios             []NoteAudio `gorm:"foreignKey:NoteID"`
}

// TableName specifies the table name for Note
func (Note) TableName() string {
	return "Note"
}

// NoteImage represents an image attached to a note
type NoteImage struct {
	ID            string     `gorm:"column:id;primaryKey"`
	NoteID        string     `gorm:"column:noteId;index;not null"`
	URL           string     `gorm:"column:url;not null"`
	GCSObjectName string     `gorm:"column:gcsObjectName;not null"` // Object name in GCS for deletion
	ExtractedText string     `gorm:"column:extractedText;type:text"`
	MimeType      string     `gorm:"column:mimeType"`
	CreatedAt     time.Time  `gorm:"column:createdAt"`
	ProcessedAt   *time.Time `gorm:"column:processedAt"`
}

// TableName specifies the table name for NoteImage
func (NoteImage) TableName() string {
	return "NoteImage"
}

// NoteAudio represents an audio file attached to a note
type NoteAudio struct {
	ID              string     `gorm:"column:id;primaryKey"`
	NoteID          string     `gorm:"column:noteId;index;not null"`
	URL             string     `gorm:"column:url;not null"`
	GCSObjectName   string     `gorm:"column:gcsObjectName;not null"` // Object name in GCS for deletion
	TranscribedText string     `gorm:"column:transcribedText;type:text"`
	MimeType        string     `gorm:"column:mimeType"`
	CreatedAt       time.Time  `gorm:"column:createdAt"`
	ProcessedAt     *time.Time `gorm:"column:processedAt"`
}

// TableName specifies the table name for NoteAudio
func (NoteAudio) TableName() string {
	return "NoteAudio"
}

// Tag represents a tag in the database
type Tag struct {
	ID        string    `gorm:"column:id;primaryKey"`
	Name      string    `gorm:"column:name;uniqueIndex:idx_Tag_user_id_name,priority:2"`
	CreatedAt time.Time `gorm:"column:createdAt"`
	UserID    string    `gorm:"column:userId;index;uniqueIndex:idx_Tag_user_id_name,priority:1"`
	Count     int       `gorm:"->"` // Computed field, read-only (not stored in DB but scannable from queries)
}

// TableName specifies the table name for Tag
func (Tag) TableName() string {
	return "Tag"
}

// NoteTag represents the many-to-many relationship between Note and Tag
type NoteTag struct {
	NoteID string `gorm:"column:noteId;primaryKey"`
	TagID  string `gorm:"column:tagId;primaryKey"`
}

// TableName specifies the table name for NoteTag
func (NoteTag) TableName() string {
	return "NoteTag"
}

// User represents a user in the database
type User struct {
	ID                    string     `gorm:"column:id;primaryKey"`
	Email                 string     `gorm:"column:email"`
	Name                  *string    `gorm:"column:name"`
	PasswordHash          string     `gorm:"column:passwordHash"`
	SubscriptionStatus    string     `gorm:"column:subscriptionStatus"`
	SubscriptionEnd       *time.Time `gorm:"column:subscriptionEnd"`
	CreatedAt             time.Time  `gorm:"column:createdAt"`
	StripeCustomerID      *string    `gorm:"column:stripeCustomerId"`
	StripeSubscriptionID  *string    `gorm:"column:stripeSubscriptionId"`
	StripePriceID         *string    `gorm:"column:stripePriceId"`
	CancelAtPeriodEnd     bool       `gorm:"column:cancelAtPeriodEnd;default:false"`
	CurrentPeriodStart    *time.Time `gorm:"column:currentPeriodStart"`
	BillingLine1          *string    `gorm:"column:billingLine1"`
	BillingLine2          *string    `gorm:"column:billingLine2"`
	BillingCity           *string    `gorm:"column:billingCity"`
	BillingState          *string    `gorm:"column:billingState"`
	BillingPostalCode     *string    `gorm:"column:billingPostalCode"`
	BillingCountry        *string    `gorm:"column:billingCountry"`
	NotionKey             *string    `gorm:"column:notionKey"`             // Notion API key for syncing (encrypted at rest using AES-256-GCM)
	NotionDatabaseName    *string    `gorm:"column:notionDatabaseName"`    // Notion database name to sync (defaults to "Journal")
	ProfileImageGCSObject *string    `gorm:"column:profileImageGCSObject"` // GCS object name for uploaded profile image
	UpdatedAt             time.Time  `gorm:"column:updatedAt"`

	// Account lockout fields
	Disabled            bool       `gorm:"column:disabled;default:false"`
	DisabledReason      *string    `gorm:"column:disabledReason"`
	FailedLoginAttempts int        `gorm:"column:failedLoginAttempts;default:0"`
	LastFailedLogin     *time.Time `gorm:"column:lastFailedLogin"`

	AIEnabled    bool       `gorm:"column:aiEnabled;not null;default:false"`
	PastDueSince *time.Time `gorm:"column:pastDueSince"`

	BillingProvider *string `gorm:"column:billingProvider"`
}

// TableName specifies the table name for User
func (User) TableName() string {
	return "User"
}

// ApiKey represents an API key in the database.
//
//nolint:revive // matches proto-generated pb.ApiKey
type ApiKey struct {
	ID        string     `gorm:"column:id;primaryKey"`
	Name      string     `gorm:"column:name"`
	KeyPrefix string     `gorm:"column:keyPrefix;index"`
	KeyHash   string     `gorm:"column:keyHash"`
	UserID    string     `gorm:"column:userId;index"`
	CreatedAt time.Time  `gorm:"column:createdAt"`
	LastUsed  *time.Time `gorm:"column:lastUsed"`
}

// TableName specifies the table name for ApiKey
func (ApiKey) TableName() string {
	return "ApiKey"
}

// SyncState tracks the last sync time per user
type SyncState struct {
	UserID       string    `gorm:"column:userId;primaryKey"`
	LastSyncedAt time.Time `gorm:"column:lastSyncedAt"`
}

// TableName specifies the table name for SyncState
func (SyncState) TableName() string {
	return "SyncState"
}

// BeforeCreate hook to generate CUID-like ID for notes
func (n *Note) BeforeCreate(_ *gorm.DB) error {
	if n.ID == "" {
		n.ID = GenerateCUID()
	}
	return nil
}

// BeforeCreate hook to generate CUID-like ID for tags
func (t *Tag) BeforeCreate(_ *gorm.DB) error {
	if t.ID == "" {
		t.ID = GenerateCUID()
	}
	return nil
}

// BeforeCreate hook to generate CUID-like ID for users
func (u *User) BeforeCreate(_ *gorm.DB) error {
	if u.ID == "" {
		u.ID = GenerateCUID()
	}
	return nil
}

// BeforeCreate hook to generate CUID-like ID for API keys
func (a *ApiKey) BeforeCreate(_ *gorm.DB) error {
	if a.ID == "" {
		a.ID = GenerateCUID()
	}
	return nil
}

// BeforeCreate hook to generate CUID-like ID for note images
func (ni *NoteImage) BeforeCreate(_ *gorm.DB) error {
	if ni.ID == "" {
		ni.ID = GenerateCUID()
	}
	return nil
}

// BeforeCreate hook to generate CUID-like ID for note audios
func (na *NoteAudio) BeforeCreate(_ *gorm.DB) error {
	if na.ID == "" {
		na.ID = GenerateCUID()
	}
	return nil
}

// GenerateCUID generates a CUID-like identifier
func GenerateCUID() string {
	const chars = "0123456789abcdefghijklmnopqrstuvwxyz"
	result := make([]byte, 25)
	result[0] = 'c'

	timestamp := time.Now().UnixMilli()
	for i := 1; i < 9; i++ {
		result[i] = chars[timestamp%36]
		timestamp /= 36
	}

	// Use crypto/rand for proper randomness
	randomBytes := make([]byte, 16)
	if _, err := rand.Read(randomBytes); err != nil {
		panic("crypto/rand.Read failed: " + err.Error())
	}
	for i := 9; i < 25; i++ {
		result[i] = chars[randomBytes[i-9]%36]
	}

	return string(result)
}

// AccountDeletionCleanup is a GCS object or prefix (ending in "/") still to be
// removed after a user's rows were deleted, kept so a retry can finish cleanup.
type AccountDeletionCleanup struct {
	UserID     string    `gorm:"column:userId;primaryKey"`
	ObjectName string    `gorm:"column:objectName;primaryKey"`
	CreatedAt  time.Time `gorm:"column:createdAt"`
}

// TableName specifies the table name for AccountDeletionCleanup
func (AccountDeletionCleanup) TableName() string {
	return "AccountDeletionCleanup"
}

// AIUsage counts AI operations performed for a user on a UTC day.
type AIUsage struct {
	UserID string    `gorm:"column:userId;primaryKey"`
	Day    time.Time `gorm:"column:day;primaryKey;type:date"`
	Count  int       `gorm:"column:count;not null;default:0"`
}

// TableName specifies the table name for AIUsage
func (AIUsage) TableName() string {
	return "AIUsage"
}

// PlaySubscription records one Google Play subscription purchase token for a user.
type PlaySubscription struct {
	PurchaseToken       string     `gorm:"column:purchaseToken;primaryKey"`
	UserID              string     `gorm:"column:userId;not null;index"`
	User                *User      `gorm:"foreignKey:UserID;references:ID;constraint:OnDelete:CASCADE"`
	ProductID           string     `gorm:"column:productId;not null"`
	BasePlanID          string     `gorm:"column:basePlanId;not null"`
	State               string     `gorm:"column:state;not null"`
	ExpiryTime          *time.Time `gorm:"column:expiryTime"`
	AutoRenewing        bool       `gorm:"column:autoRenewing;not null;default:false"`
	Acknowledged        bool       `gorm:"column:acknowledged;not null;default:false"`
	Superseded          bool       `gorm:"column:superseded;not null;default:false"`
	LinkedPurchaseToken *string    `gorm:"column:linkedPurchaseToken"`
	CreatedAt           time.Time  `gorm:"column:createdAt;not null"`
	UpdatedAt           time.Time  `gorm:"column:updatedAt;not null"`
}

// TableName specifies the table name for PlaySubscription
func (PlaySubscription) TableName() string {
	return "PlaySubscription"
}
