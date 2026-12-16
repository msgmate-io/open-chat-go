package database

import (
	"errors"
	"strings"

	"gorm.io/gorm"
)

// Label / tag target kinds. Labels are attached to a single entity of one of
// these kinds and are stored independently of the per-chat configuration
// (open-chat-go-ci#1649).
const (
	LabelTargetUser    = "user"
	LabelTargetBot     = "bot"
	LabelTargetContact = "contact"
)

// Label sources. `self` labels are user managed, `integration` labels are
// derived from the integration a bot was registered through and `system`
// labels are reserved for backend bookkeeping.
const (
	LabelSourceSelf        = "self"
	LabelSourceIntegration = "integration"
	LabelSourceSystem      = "system"
)

// Reserved label prefixes may only be written by the backend, never by a user
// or bot editing its own profile.
var reservedLabelPrefixes = []string{LabelSourceIntegration + ":", LabelSourceSystem + ":"}

// MaxLabelsPerTarget caps the number of self managed labels of one target.
const MaxLabelsPerTarget = 32

// ErrReservedLabel is returned when a caller tries to write or remove a label
// that is owned by the backend.
var ErrReservedLabel = errors.New("label is reserved")

// ErrTooManyLabels is returned when a target already carries MaxLabelsPerTarget
// self managed labels.
var ErrTooManyLabels = errors.New("too many labels")

// EntityLabel is a first class label (tag) attached to a user, bot or contact.
// Rows are indexed by target and by label so labels can be used to identify and
// find whole groups of users or bots (e.g. `integration:opencode`).
type EntityLabel struct {
	Model
	TargetKind      string `json:"target_kind" gorm:"size:32;not null;index:idx_entity_label_target,priority:1"`
	TargetId        uint   `json:"target_id" gorm:"not null;index:idx_entity_label_target,priority:2"`
	Label           string `json:"label" gorm:"size:96;not null;index:idx_entity_label_label"`
	Source          string `json:"source" gorm:"size:32;not null;default:self"`
	CreatedByUserId uint   `json:"created_by_user_id,omitempty" gorm:"index"`
}

// EnsureEntityLabelTable registers the label table with the shared AutoMigrate
// table list (backend/database/tables.go).
func init() {
	Tabels = append(Tabels, &EntityLabel{})
}

// IsReservedLabel reports whether the (already normalized) label is owned by the
// backend and must not be modified through the self service APIs.
func IsReservedLabel(label string) bool {
	for _, prefix := range reservedLabelPrefixes {
		if strings.HasPrefix(label, prefix) {
			return true
		}
	}
	return false
}

// NormalizeLabel lower-cases, trims and sanitizes a single label. It keeps the
// characters that are useful for namespaced labels such as `integration:name`.
func NormalizeLabel(raw string) string {
	lowered := strings.ToLower(strings.TrimSpace(raw))
	lowered = strings.ReplaceAll(lowered, " ", "-")

	var b strings.Builder
	for _, r := range lowered {
		switch {
		case r >= 'a' && r <= 'z':
			b.WriteRune(r)
		case r >= '0' && r <= '9':
			b.WriteRune(r)
		case r == ':' || r == '-' || r == '_' || r == '.' || r == '/' || r == '+' || r == '@':
			b.WriteRune(r)
		}
	}

	out := strings.Trim(b.String(), ":-_./")
	if len(out) > 96 {
		out = out[:96]
		out = strings.Trim(out, ":-_./")
	}
	return out
}

// NormalizeLabels normalizes and de-duplicates a label list, preserving order.
func NormalizeLabels(raw []string) []string {
	out := make([]string, 0, len(raw))
	seen := make(map[string]struct{}, len(raw))
	for _, item := range raw {
		label := NormalizeLabel(item)
		if label == "" {
			continue
		}
		if _, ok := seen[label]; ok {
			continue
		}
		seen[label] = struct{}{}
		out = append(out, label)
	}
	return out
}

// LabelsForTarget returns the labels attached to one entity, sorted
// alphabetically.
func LabelsForTarget(DB *gorm.DB, kind string, id uint) ([]string, error) {
	labels := []string{}
	if DB == nil || id == 0 {
		return labels, nil
	}
	var rows []EntityLabel
	if err := DB.Where("target_kind = ? AND target_id = ?", kind, id).Order("label asc").Find(&rows).Error; err != nil {
		return nil, err
	}
	for _, row := range rows {
		labels = append(labels, row.Label)
	}
	return labels, nil
}

// LabelsForTargets returns the labels of several entities of the same kind,
// keyed by target id. Used to decorate list payloads with a single query.
func LabelsForTargets(DB *gorm.DB, kind string, ids []uint) (map[uint][]string, error) {
	out := make(map[uint][]string, len(ids))
	if DB == nil || len(ids) == 0 {
		return out, nil
	}
	var rows []EntityLabel
	if err := DB.Where("target_kind = ? AND target_id IN ?", kind, ids).Order("label asc").Find(&rows).Error; err != nil {
		return nil, err
	}
	for _, row := range rows {
		out[row.TargetId] = append(out[row.TargetId], row.Label)
	}
	return out, nil
}

func countSelfLabels(DB *gorm.DB, kind string, id uint) (int64, error) {
	var count int64
	err := DB.Model(&EntityLabel{}).
		Where("target_kind = ? AND target_id = ? AND source = ?", kind, id, LabelSourceSelf).
		Count(&count).Error
	return count, err
}

// AddEntityLabel attaches a single label to an entity. It is idempotent.
func AddEntityLabel(DB *gorm.DB, kind string, id uint, rawLabel string, source string, actorId uint) (*EntityLabel, error) {
	label := NormalizeLabel(rawLabel)
	if label == "" || id == 0 {
		return nil, errors.New("invalid label or target")
	}
	if source == "" {
		source = LabelSourceSelf
	}
	if source == LabelSourceSelf && IsReservedLabel(label) {
		return nil, ErrReservedLabel
	}

	var existing EntityLabel
	err := DB.Where("target_kind = ? AND target_id = ? AND label = ?", kind, id, label).First(&existing).Error
	if err == nil {
		return &existing, nil
	}
	if !errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, err
	}

	if source == LabelSourceSelf {
		count, err := countSelfLabels(DB, kind, id)
		if err != nil {
			return nil, err
		}
		if count >= MaxLabelsPerTarget {
			return nil, ErrTooManyLabels
		}
	}

	row := EntityLabel{
		TargetKind:      kind,
		TargetId:        id,
		Label:           label,
		Source:          source,
		CreatedByUserId: actorId,
	}
	if err := DB.Create(&row).Error; err != nil {
		return nil, err
	}
	return &row, nil
}

// SetEntityLabels replaces all labels of `source` on an entity with the given
// list and returns the resulting labels. Backend owned labels of other sources
// are preserved.
func SetEntityLabels(DB *gorm.DB, kind string, id uint, rawLabels []string, source string, actorId uint) ([]string, error) {
	if source == "" {
		source = LabelSourceSelf
	}
	labels := NormalizeLabels(rawLabels)
	for _, label := range labels {
		if source == LabelSourceSelf && IsReservedLabel(label) {
			return nil, ErrReservedLabel
		}
	}
	if source == LabelSourceSelf && len(labels) > MaxLabelsPerTarget {
		return nil, ErrTooManyLabels
	}

	err := DB.Transaction(func(tx *gorm.DB) error {
		if err := tx.Where("target_kind = ? AND target_id = ? AND source = ?", kind, id, source).
			Delete(&EntityLabel{}).Error; err != nil {
			return err
		}
		for _, label := range labels {
			row := EntityLabel{
				TargetKind:      kind,
				TargetId:        id,
				Label:           label,
				Source:          source,
				CreatedByUserId: actorId,
			}
			if err := tx.Create(&row).Error; err != nil {
				return err
			}
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	return LabelsForTarget(DB, kind, id)
}

// RemoveEntityLabel detaches a single label from an entity. Reserved
// (integration/system) labels can only be removed by backend callers.
func RemoveEntityLabel(DB *gorm.DB, kind string, id uint, rawLabel string, allowReserved bool) error {
	label := NormalizeLabel(rawLabel)
	if label == "" || id == 0 {
		return errors.New("invalid label or target")
	}
	if IsReservedLabel(label) && !allowReserved {
		return ErrReservedLabel
	}
	return DB.Where("target_kind = ? AND target_id = ? AND label = ?", kind, id, label).
		Delete(&EntityLabel{}).Error
}

// RemoveEntityLabels drops every label of one target, used when the referenced
// entity goes away.
func RemoveEntityLabels(DB *gorm.DB, kind string, id uint) error {
	return DB.Where("target_kind = ? AND target_id = ?", kind, id).Delete(&EntityLabel{}).Error
}

// LabelGroup is one label plus the number of entities carrying it.
type LabelGroup struct {
	Label string `json:"label"`
	Count int64  `json:"count"`
}

// LabelGroups lists the labels used by one kind of entity together with their
// usage count, optionally filtered by a label prefix (e.g. `integration:`).
func LabelGroups(DB *gorm.DB, kind string, prefix string) ([]LabelGroup, error) {
	groups := []LabelGroup{}
	query := DB.Model(&EntityLabel{}).
		Select("label, COUNT(*) as count").
		Where("target_kind = ?", kind)
	if NormalizeLabel(prefix) != "" {
		query = query.Where("label LIKE ?", NormalizeLabel(prefix)+"%")
	}
	if err := query.Group("label").Order("label asc").Scan(&groups).Error; err != nil {
		return nil, err
	}
	return groups, nil
}

// TargetsWithLabel returns the ids of all entities of `kind` carrying the given
// label. This is the building block for "find a group of bots/users" queries.
func TargetsWithLabel(DB *gorm.DB, kind string, rawLabel string) ([]uint, error) {
	label := NormalizeLabel(rawLabel)
	ids := []uint{}
	if label == "" {
		return ids, nil
	}
	err := DB.Model(&EntityLabel{}).
		Where("target_kind = ? AND label = ?", kind, label).
		Order("target_id asc").
		Pluck("target_id", &ids).Error
	if err != nil {
		return nil, err
	}
	return ids, nil
}

// EnsureIntegrationLabel makes sure a bot registered through an integration
// automatically carries the `integration:<name>` label.
func EnsureIntegrationLabel(DB *gorm.DB, kind string, id uint, integration string) error {
	name := NormalizeLabel(integration)
	if name == "" || id == 0 {
		return nil
	}
	_, err := AddEntityLabel(DB, kind, id, LabelSourceIntegration+":"+name, LabelSourceIntegration, 0)
	return err
}
