package database

import "encoding/json"

// MCPIntegrationConfig stores owner-scoped external MCP server configuration.
//
// Model migration/registration is provided by the compiled MCP integration module.
type MCPIntegrationConfig struct {
	Model
	OwnerUserId uint            `json:"owner_user_id" gorm:"index;uniqueIndex:idx_mcp_integration_owner_name"`
	OwnerUser   User            `json:"-" gorm:"foreignKey:OwnerUserId;references:ID;constraint:OnUpdate:CASCADE,OnDelete:CASCADE;"`
	Name        string          `json:"name" gorm:"size:160;uniqueIndex:idx_mcp_integration_owner_name"`
	Config      json.RawMessage `json:"config" gorm:"type:jsonb"`
	AuthData    json.RawMessage `json:"auth_data" gorm:"type:jsonb"`
	AuthSession json.RawMessage `json:"auth_session" gorm:"type:jsonb"`
	Enabled     bool            `json:"enabled" gorm:"default:true;index"`
}

// MCPIntegrationUserAuth stores per-user authorization state for an MCP server
// config marked with config.auth.per_user=true. The table is migrated by the
// MCP integration's ModelProviders; the core only reads/updates it at MCP tool
// execution time and in OAuth callbacks.
type MCPIntegrationUserAuth struct {
	Model
	MCPIntegrationConfigId uint            `json:"mcp_integration_config_id" gorm:"column:mcp_integration_config_id;index;uniqueIndex:idx_mcp_user_auth_config_user"`
	UserId                 uint            `json:"user_id" gorm:"index;uniqueIndex:idx_mcp_user_auth_config_user"`
	AuthData               json.RawMessage `json:"auth_data" gorm:"type:jsonb"`
	AuthSession            json.RawMessage `json:"auth_session" gorm:"type:jsonb"`
}

func (MCPIntegrationUserAuth) TableName() string {
	return "mcp_integration_user_auths"
}
