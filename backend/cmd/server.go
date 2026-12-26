package cmd

import (
	"backend/api/chats"
	"backend/api/msgmate"
	userapi "backend/api/user"
	"backend/database"
	"backend/integrationhost"
	"backend/integrations"
	"backend/providerregistry"
	"backend/queue"
	"backend/runtimecfg"
	"backend/server"
	"backend/server/util"
	"backend/workqueue"
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"net"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"strings"
	"syscall"
	"time"
	"unicode"

	"github.com/google/uuid"
	"github.com/hibiken/asynq"
	"github.com/hibiken/asynqmon"
	"github.com/urfave/cli/v3"
	"golang.org/x/crypto/bcrypt"
	"gorm.io/gorm"

	"backend/logging"
)

// generateRandomPassword generates a secure random password with:
// - At least 16 characters
// - Contains uppercase and lowercase letters
// - Contains numbers
// - Contains special characters
func generateRandomPassword() (string, error) {
	const (
		lowercase = "abcdefghijklmnopqrstuvwxyz"
		uppercase = "ABCDEFGHIJKLMNOPQRSTUVWXYZ"
		numbers   = "0123456789"
		special   = "!@#$%^&*()_+-=[]{}|;:,.<>?"
		allChars  = lowercase + uppercase + numbers + special
	)

	// Ensure at least one of each required character type
	password := make([]byte, 16)

	// Use crypto/rand for secure random selection
	randomBytes := make([]byte, 16)
	if _, err := rand.Read(randomBytes); err != nil {
		return "", err
	}

	password[0] = lowercase[int(randomBytes[0])%len(lowercase)]
	password[1] = uppercase[int(randomBytes[1])%len(uppercase)]
	password[2] = numbers[int(randomBytes[2])%len(numbers)]
	password[3] = special[int(randomBytes[3])%len(special)]

	// Fill the rest randomly
	for i := 4; i < 16; i++ {
		password[i] = allChars[int(randomBytes[i])%len(allChars)]
	}

	// Shuffle the password to avoid predictable patterns
	shuffleBytes := make([]byte, 16)
	if _, err := rand.Read(shuffleBytes); err != nil {
		return "", err
	}
	for i := len(password) - 1; i > 0; i-- {
		j := int(shuffleBytes[i]) % (i + 1)
		password[i], password[j] = password[j], password[i]
	}

	return string(password), nil
}

// validatePasswordStrength validates that a password meets security requirements:
// - At least 8 characters long
// - Contains letters and numbers
// - Contains at least one special character
func validatePasswordStrength(password string) error {
	if len(password) < 8 {
		return fmt.Errorf("password must be at least 8 characters long")
	}

	hasLetter := false
	hasNumber := false
	hasSpecial := false

	for _, char := range password {
		switch {
		case unicode.IsLetter(char):
			hasLetter = true
		case unicode.IsNumber(char):
			hasNumber = true
		case unicode.IsPunct(char) || unicode.IsSymbol(char):
			hasSpecial = true
		}
	}

	if !hasLetter {
		return fmt.Errorf("password must contain at least one letter")
	}
	if !hasNumber {
		return fmt.Errorf("password must contain at least one number")
	}
	if !hasSpecial {
		return fmt.Errorf("password must contain at least one special character")
	}

	return nil
}

// @doc:open-chat-provider-env-vars
// Model provider credentials are read from the process environment (or the
// matching bootstrap/runtime configuration) when a managed provider backend is
// used. Set the variables for the providers you intend to serve:
//
// - OPENAI_API_KEY
// - ANTHROPIC_API_KEY and optional ANTHROPIC_API_HOST
// - DEEPINFRA_API_KEY
// - GROQ_API_KEY
// - LITELLM_API_KEY and optional LITELLM_API_HOST
// - MSGMATE_CLUSTER_API_KEY and optional MSGMATE_CLUSTER_HOST
// - OPENROUTER_API_KEY
// - IONOS_API_KEY
// - any <NAME>_API_KEY (and optional <NAME>_API_HOST, or the older
//   <NAME>_HOST_URL spelling) to register a custom provider called <name>;
//   see backend/providerregistry (ci#1208)
// - OPEN_CHAT_SEAL_KEY for sealing sensitive values at rest
//
// These values are treated as secrets by the bootstrap tooling. Provide them
// through your orchestrator's secret store instead of committing them to a
// configuration file or repository.

// @doc:open-chat-server-command-options
// The single `open-chat` binary exposes the runtime, a background worker, a
// one-shot interaction runner and an API client. Configuration is resolved from
// `open-chat.json` first, then environment variables, then explicit CLI flags
// (the later source wins); existing environment variables are preserved unless
// `--config-override-env` / OPEN_CHAT_CONFIG_OVERRIDE_ENV is set.
//
// Subcommands:
//   - server: API, optional embedded Asynq worker and compiled frontend
//   - worker: background worker only, for split API/worker deployments
//   - run: create a single interaction and print the bot reply
//   - client: authenticated API calls for scripts and pipelines
//   - install: install the binary and register the OS service (systemd, launchd,
//     Windows SCM, ...) via github.com/kardianos/service
//   - uninstall: stop and remove the OS service (and the installed binary)
//   - status: report service install/run state and whether a server answers
//   - service run: hidden entrypoint invoked by the OS service manager
//
// `open-chat server` runtime behavior is driven by CLI flags and their matching
// environment variables:
//   - DB backend/path and debug/reset toggles, plus SETUP_TEST_USERS
//   - host/port binding and bootstrap credentials for root, bot, and extra users
//   - default model catalogue: optional `models:` section in the open-chat
//     config (`models.extra` / `models.allowlist`), or the legacy
//     EXTRA_MODELS_JSON / --extra-models-json (path or inline JSON array) and
//     OPEN_CHAT_MODEL_ALLOWLIST sources
//   - optional bot/SSH/opencode bootstrap config files or inline JSON specs
//   - Redis connection options used by Asynq and Asynqmon, with auto/external/
//     embedded modes
//   - optional embedded worker via START_WORKER and ASYNQ_CONCURRENCY
//   - browser token lifetimes, CORS allowlist and PUBLIC_BASE_URL
func GetServerFlags() []cli.Flag {
	flags := []cli.Flag{
		&cli.StringFlag{
			Sources: cli.EnvVars("DB_BACKEND"),
			Name:    "db-backend",
			Aliases: []string{"db"},
			Value:   "sqlite",
			Usage:   "database driver to use",
		},
		&cli.StringFlag{
			Sources: cli.EnvVars("DB_PATH"),
			Name:    "db-path",
			Aliases: []string{"dp"},
			Value:   "data.db",
			Usage:   "For sqlite the path to the database file",
		},
		&cli.BoolFlag{
			Sources: cli.EnvVars("DEBUG"),
			Name:    "debug",
			Aliases: []string{"d"},
			Value:   true, // TODO default to false
			Usage:   "enable debug mode",
		},
		&cli.BoolFlag{
			Sources: cli.EnvVars("SETUP_TEST_USERS"),
			Name:    "setup-test-users",
			Aliases: []string{"stu"},
			Value:   false,
			Usage:   "setup test users",
		},
		&cli.BoolFlag{
			Sources: cli.EnvVars("RESET_DB"),
			Name:    "reset-db",
			Aliases: []string{"rdb"},
			Value:   false,
		},
		&cli.StringFlag{
			Sources: cli.EnvVars("HOST"),
			Name:    "host",
			Aliases: []string{"b"},
			Value:   "127.0.0.1",
			Usage:   "server bind address",
		},
		&cli.Uint16Flag{
			Sources: cli.EnvVars("PORT"),
			Name:    "port",
			Aliases: []string{"p"},
			Value:   1984,
			Usage:   "server port",
		},
		&cli.StringFlag{
			Sources: cli.EnvVars("ROOT_CREDENTIALS"),
			Name:    "root-credentials",
			Aliases: []string{"rc"},
			Usage:   "root credentials",
			Value:   defaultRootCredentialsValue,
		},
		&cli.StringFlag{
			Sources: cli.EnvVars("ADMIN_EMAIL"),
			Name:    "admin-email",
			Usage:   "email of the singleton admin; pins the password account to the identity-provider identity (ci#1111)",
		},
		&cli.StringFlag{
			Sources: cli.EnvVars("DEFAULT_BOT_CREDENTIALS"),
			Name:    "default-bot",
			Aliases: []string{"botc"},
			Usage:   "bot login credentials",
			Value:   GetBuildTimeDefaultBot(),
		},
		&cli.StringSliceFlag{
			Sources: cli.EnvVars("CREATE_EXTRA_USER"),
			Name:    "create-extra-user",
			Usage:   "optional extra users in username:password format; can be repeated",
		},
		&cli.StringSliceFlag{
			Sources: cli.EnvVars("CREATE_EXTRA_BOT"),
			Name:    "create-extra-bot",
			Usage:   "optional extra automated bot users in username:password format; can be repeated",
		},
		&cli.StringSliceFlag{
			Sources: cli.EnvVars("ADD_BOT_FROM_CONFIG"),
			Name:    "add-bot-from-config",
			Usage:   "path(s) or inline JSON object/array defining additional bots; can be repeated",
		},
		&cli.StringSliceFlag{
			Sources: cli.EnvVars("ADD_SSH_KEYS_FROM_CONFIG"),
			Name:    "add-ssh-keys-from-config",
			Usage:   "path(s) or inline JSON object/array defining SSH keys; can be repeated",
		},
		&cli.StringSliceFlag{
			Sources: cli.EnvVars("ADD_SSH_SERVERS_FROM_CONFIG"),
			Name:    "add-ssh-servers-from-config",
			Usage:   "path(s) or inline JSON object/array defining SSH servers; can be repeated",
		},
		&cli.StringSliceFlag{
			Sources: cli.EnvVars("ADD_SSH_KEY_GRANTS_FROM_CONFIG"),
			Name:    "add-ssh-key-grants-from-config",
			Usage:   "path(s) or inline JSON object/array defining SSH key grants; can be repeated",
		},
		&cli.StringSliceFlag{
			Sources: cli.EnvVars("ADD_SSH_SERVER_GRANTS_FROM_CONFIG"),
			Name:    "add-ssh-server-grants-from-config",
			Usage:   "path(s) or inline JSON object/array defining SSH server grants; can be repeated",
		},
		&cli.StringSliceFlag{
			Sources: cli.EnvVars("ADD_SSH_DEFAULT_OWNER"),
			Name:    "add-ssh-default-owner",
			Usage:   "default SSH bootstrap owner username/email/name; can be repeated",
		},
		&cli.StringFlag{
			Sources: cli.EnvVars("EXTRA_MODELS_JSON"),
			Name:    "extra-models-json",
			Usage:   "legacy extra default models: filesystem path to a JSON array, or an inline JSON array string (the open-chat config models.extra section takes precedence when present)",
			Value:   "",
		},
		&cli.StringFlag{
			Sources: cli.EnvVars("FRONTEND_PROXY"),
			Name:    "frontend-proxy",
			Aliases: []string{"fpx"},
			Usage:   "Path '' for no proxy, e.g.: 'http://localhost:5173/' for remix",
			Value:   "",
		},
		&cli.BoolFlag{
			Sources: cli.EnvVars("START_WORKER"),
			Name:    "start-worker",
			Aliases: []string{"sw"},
			Value:   true,
			Usage:   "Start embedded asynq worker in server process",
		},
		&cli.IntFlag{
			Sources: cli.EnvVars("ASYNQ_CONCURRENCY"),
			Name:    "asynq-concurrency",
			Usage:   "Number of concurrent worker goroutines",
			Value:   10,
		},
		&cli.BoolFlag{
			Sources: cli.EnvVars("DB_SKIP_MIGRATIONS"),
			Name:    "skip-migrations",
			Usage:   "skip the automatic database migration pass (set on secondary processes so they do not race the primary process)",
			Value:   false,
		},
		&cli.BoolFlag{
			Sources: cli.EnvVars("WORKER_SCHEDULER"),
			Name:    "run-scheduler",
			Usage:   "run the integration scheduler in this process (exactly one process must own it)",
			Value:   true,
		},
		&cli.BoolFlag{
			Sources: cli.EnvVars("SIGNUP_REQUIRES_ADMIN_APPROVAL"),
			Name:    "signup-requires-admin-approval",
			Usage:   "Require admin approval for new user signup",
			Value:   false,
		},
		&cli.StringFlag{
			Sources: cli.EnvVars("CORS_ALLOWED_ORIGINS"),
			Name:    "cors-allowed-origins",
			Usage:   "comma separated allowlist of cross-origin browser origins (scheme://host[:port]); wildcards are rejected; empty disables cross-origin API access",
			Value:   "",
		},
		&cli.StringFlag{
			Sources: cli.EnvVars("PUBLIC_BASE_URL"),
			Name:    "public-base-url",
			Usage:   "canonical public origin (scheme://host[:port]) advertised to external clients, e.g. in browser token exchange responses",
			Value:   "",
		},
		&cli.IntFlag{
			Sources: cli.EnvVars("BROWSER_TOKEN_TTL_SECONDS"),
			Name:    "browser-token-ttl-seconds",
			Usage:   "default lifetime in seconds for exchanged browser tokens",
			Value:   900,
		},
		&cli.IntFlag{
			Sources: cli.EnvVars("BROWSER_TOKEN_MAX_TTL_SECONDS"),
			Name:    "browser-token-max-ttl-seconds",
			Usage:   "maximum lifetime in seconds for exchanged browser tokens",
			Value:   3600,
		},
		&cli.IntFlag{
			Sources: cli.EnvVars("BROWSER_TOKEN_MAX_ACTIVE_PER_USER"),
			Name:    "browser-token-max-active-per-user",
			Usage:   "maximum number of active browser tokens per user; oldest browser tokens are evicted when the limit is exceeded",
			Value:   10,
		},
		&cli.StringFlag{
			Sources: cli.EnvVars("OPEN_CHAT_SECRET_PASSWORD"),
			Name:    "secret-password",
			Usage:   "password used to unseal config `secrets:` blocks at startup",
		},
		&cli.StringFlag{
			Sources: cli.EnvVars("OPEN_CHAT_SECRET_PASSWORD_FILE"),
			Name:    "secret-password-file",
			Usage:   "path to a file containing the config secret password",
		},
	}

	flags = append(flags, GetRedisFlags()...)
	return flags
}

func parseCredentials(raw, label string) (string, string, error) {
	parts := strings.SplitN(raw, ":", 2)
	if len(parts) != 2 || parts[0] == "" || parts[1] == "" {
		return "", "", fmt.Errorf("%s must be in format username:password", label)
	}
	return parts[0], parts[1], nil
}

const defaultRootCredentialsValue = "admin:random"

// resolveRootCredentials determines the credentials used to bootstrap the
// (singleton) admin account. ROOT_CREDENTIALS (env or flag) takes precedence;
// otherwise the "admin" entry from the bootstrap.users configuration is used.
// When neither source is available the server fails to start instead of
// silently generating an unknown admin password.
func resolveRootCredentials(c *cli.Command, userSpecs []string) (string, error) {
	rootCreds := c.String("root-credentials")
	if strings.TrimSpace(os.Getenv("ROOT_CREDENTIALS")) != "" {
		return rootCreds, nil
	}
	if rootCreds != "" && rootCreds != defaultRootCredentialsValue {
		// Explicitly provided via flag/alias.
		return rootCreds, nil
	}

	// Without an explicit ROOT_CREDENTIALS the admin account is bootstrapped
	// from the open-chat.json "bootstrap.users" entry for "admin" when present.
	adminConfig, err := findAdminBootstrapUser(userSpecs)
	if err != nil {
		return "", err
	}
	if adminConfig == nil {
		return "", errors.New("ROOT_CREDENTIALS is not set and no 'admin' user is declared in bootstrap.users; provide one of them so the admin account can be bootstrapped")
	}

	fmt.Printf("Bootstrapping admin user from bootstrap.users entry (ROOT_CREDENTIALS not set)\n")
	return adminConfig.Username + ":" + adminConfig.Password, nil
}

// findAdminBootstrapUser scans the bootstrap.users specs for an entry that
// bootstraps the "admin" user and returns its configuration, or nil when none
// of the specs declare an admin entry.
func findAdminBootstrapUser(specs []string) (*userBootstrapConfig, error) {
	for _, spec := range specs {
		configs, err := loadUserBootstrapConfigsFromSpec(spec)
		if err != nil {
			return nil, err
		}
		for _, cfg := range configs {
			if strings.EqualFold(strings.TrimSpace(cfg.Username), "admin") && strings.TrimSpace(cfg.Password) != "" {
				found := cfg
				return &found, nil
			}
		}
	}
	return nil, nil
}

// advertisedHost returns the host to publish in the backend's own base URL.
//
// ci#1234: an empty --host (HOST) is a valid *bind* address (all interfaces), but
// using it as an advertised host produces "http://:<port>" — a URL with no
// authority, which no client can dial. In-pod callers (the queue worker, the
// integration tool bridge) must reach this backend over loopback, so an empty
// bind address advertises 127.0.0.1 — the same value
// workqueue.DefaultBackendHost uses as its fallback.
func advertisedHost(host string) string {
	if trimmed := strings.TrimSpace(host); trimmed != "" {
		return trimmed
	}
	return "127.0.0.1"
}

func normalizeSessionCookieDomain(host string) string {
	host = strings.TrimSpace(host)
	host = strings.Trim(host, "[]")
	if host == "" {
		return ""
	}

	if host == "0.0.0.0" || host == "::" || host == "localhost" {
		return ""
	}

	if ip := net.ParseIP(host); ip != nil {
		return ""
	}

	return host
}

type bootstrapUserSpec struct {
	Label                        string
	Credentials                  string
	Email                        string
	IsAdmin                      bool
	IsAutomated                  bool
	SingletonAdmin               bool
	ValidateStrength             bool
	SuppressGeneratedPasswordLog bool
	TwoFactorSecret              string
	TwoFactorRecoveryCodes       []string
}

func nextAvailableUsername(DB *gorm.DB, base string) (string, error) {
	base = strings.TrimSpace(base)
	if base == "" {
		base = "user"
	}
	for i := 0; i < 1000; i++ {
		candidate := base
		if i > 0 {
			candidate = fmt.Sprintf("%s_%d", base, i+1)
		}
		var count int64
		if err := DB.Model(&database.User{}).Where("username = ?", candidate).Count(&count).Error; err != nil {
			return "", err
		}
		if count == 0 {
			return candidate, nil
		}
	}
	return "", fmt.Errorf("failed to resolve unique username for %q", base)
}

func nextAvailableEmail(DB *gorm.DB, localPart string) (string, error) {
	localPart = strings.TrimSpace(localPart)
	if localPart == "" {
		localPart = "user"
	}
	for i := 0; i < 1000; i++ {
		candidateLocal := localPart
		if i > 0 {
			candidateLocal = fmt.Sprintf("%s_%d", localPart, i+1)
		}
		candidate := candidateLocal + "@legacy.local"
		var count int64
		if err := DB.Model(&database.User{}).Where("email = ?", candidate).Count(&count).Error; err != nil {
			return "", err
		}
		if count == 0 {
			return candidate, nil
		}
	}
	return "", fmt.Errorf("failed to resolve unique email for %q", localPart)
}

func renameReservedAdminUsernameConflicts(DB *gorm.DB, excludeUserID uint) error {
	q := DB.Where("username = ?", "admin")
	if excludeUserID != 0 {
		q = q.Where("id <> ?", excludeUserID)
	}

	conflicts := []database.User{}
	if err := q.Find(&conflicts).Error; err != nil {
		return err
	}

	for _, conflict := range conflicts {
		// TODO: stop auto-renaming reserved "admin" username and fail startup after legacy deployments migrate.
		candidate, err := nextAvailableUsername(DB, fmt.Sprintf("admin_legacy_%d", conflict.ID))
		if err != nil {
			return err
		}
		if err := DB.Model(&database.User{}).Where("id = ?", conflict.ID).Update("username", candidate).Error; err != nil {
			return err
		}
		if strings.EqualFold(strings.TrimSpace(conflict.Email), "admin") {
			emailCandidate, emailErr := nextAvailableEmail(DB, candidate)
			if emailErr != nil {
				return emailErr
			}
			if err := DB.Model(&database.User{}).Where("id = ?", conflict.ID).Update("email", emailCandidate).Error; err != nil {
				return err
			}
		}
	}

	return nil
}

// bootstrapPasswordHash turns a resolved bootstrap password into the value
// stored in users.password_hash: a pre-hashed bcrypt secret (`hashed_<bcrypt>`)
// is used verbatim, everything else is bcrypt-hashed here.
func bootstrapPasswordHash(password string) (string, error) {
	if strings.HasPrefix(password, "hashed_") {
		return strings.TrimPrefix(password, "hashed_"), nil
	}
	hashedPassword, err := bcrypt.GenerateFromPassword([]byte(password), bcrypt.DefaultCost)
	if err != nil {
		return "", err
	}
	return string(hashedPassword), nil
}

// unusablePasswordHash reports whether a stored hash can never satisfy a
// bcrypt password check, i.e. the account has no local password at all. Only
// such rows are re-seeded from the bootstrap credentials; a real hash is left
// untouched so an operator's own password is never silently replaced.
func unusablePasswordHash(hash string) bool {
	trimmed := strings.TrimSpace(hash)
	if trimmed == "" {
		return true
	}
	if _, err := bcrypt.Cost([]byte(trimmed)); err != nil {
		return true
	}
	return false
}

// flagDuplicateAdminAccounts reports (and only reports) a deployment that already
// carries two admin rows - the `open-chat-go-admin` + `admin` pair from ci#1111.
// Merging is a destructive operator decision: bots, chats and API keys hang off
// both rows, so this only logs which accounts are affected.
func flagDuplicateAdminAccounts(DB *gorm.DB) {
	duplicates, err := database.FindDuplicateAdminAccounts(DB)
	if err != nil {
		fmt.Printf("WARNING: could not check for duplicate admin accounts: %v\n", err)
		return
	}
	if len(duplicates) < 2 {
		return
	}
	descriptions := make([]string, 0, len(duplicates))
	for i := range duplicates {
		descriptions = append(descriptions, fmt.Sprintf("%s (uuid %s, email %q)", duplicates[i].Username, duplicates[i].UUID, duplicates[i].Email))
	}
	fmt.Printf("WARNING: %d admin accounts exist for the same deployment: %s; accounts are NOT merged, link them to one identity manually if they are the same person\n",
		len(duplicates), strings.Join(descriptions, ", "))
}

// bootstrapPasswordWillBeStored reports whether the bootstrap password declared
// for this account is going to be persisted. A running deployment keeps its
// existing hash, so a legacy (pre-policy) password must not be re-validated
// just because an unrelated config change re-ran the seed.
func bootstrapPasswordWillBeStored(DB *gorm.DB, username string, singletonAdmin bool) (bool, error) {
	if singletonAdmin {
		var admin database.User
		err := DB.First(&admin, "is_admin = ?", true).Error
		switch {
		case err == nil:
			// Only an unusable hash is restored from the declared password.
			return unusablePasswordHash(admin.PasswordHash), nil
		case errors.Is(err, gorm.ErrRecordNotFound):
			return true, nil
		default:
			return false, err
		}
	}
	var existing database.User
	err := DB.First(&existing, "email = ? OR username = ?", username, username).Error
	switch {
	case err == nil:
		return false, nil
	case errors.Is(err, gorm.ErrRecordNotFound):
		return true, nil
	default:
		return false, err
	}
}

func ensureSingletonAdminUser(DB *gorm.DB, password string, isAutomated bool) (*database.User, error) {
	if err := renameReservedAdminUsernameConflicts(DB, 0); err != nil {
		return nil, err
	}

	var admin database.User
	err := DB.First(&admin, "is_admin = ?", true).Error
	if err == nil {
		if err := renameReservedAdminUsernameConflicts(DB, admin.ID); err != nil {
			return nil, err
		}
		updates := map[string]interface{}{}
		if strings.TrimSpace(admin.Username) != "admin" {
			updates["username"] = "admin"
		}
		if strings.TrimSpace(admin.Name) == "" {
			updates["name"] = "admin"
		}
		if isAutomated && !admin.IsAutomated {
			updates["is_automated"] = true
		}
		// The singleton admin may have been provisioned without a local
		// password (an identity-provider / bridge login creates the row with an
		// empty hash, see integrationhost.usersAdapter.Create). Such an account
		// can never satisfy a password confirmation, which locks the configured
		// master password out of every re-authenticated admin action (for
		// example unlocking the raw config view). Restore the bootstrap password
		// in that case only: a real password is never overwritten here.
		if unusablePasswordHash(admin.PasswordHash) {
			restoredHash, hashErr := bootstrapPasswordHash(password)
			if hashErr != nil {
				return nil, hashErr
			}
			updates["password_hash"] = restoredHash
			fmt.Printf("Restored the bootstrap password for admin %q (stored hash was not a usable password)\n", admin.Username)
		}
		if len(updates) > 0 {
			if err := DB.Model(&admin).Updates(updates).Error; err != nil {
				return nil, err
			}
			if reloadErr := DB.First(&admin, "id = ?", admin.ID).Error; reloadErr != nil {
				return nil, reloadErr
			}
		}
		return &admin, nil
	}
	if err != gorm.ErrRecordNotFound {
		return nil, err
	}

	passwordHash, hashErr := bootstrapPasswordHash(password)
	if hashErr != nil {
		return nil, hashErr
	}

	adminEmail, emailErr := nextAvailableEmail(DB, "admin")
	if emailErr != nil {
		return nil, emailErr
	}

	admin = database.User{
		Name:         "admin",
		Username:     "admin",
		Email:        adminEmail,
		PasswordHash: passwordHash,
		ContactToken: uuid.NewString(),
		IsAdmin:      true,
		IsAutomated:  isAutomated,
	}
	if err := DB.Create(&admin).Error; err != nil {
		return nil, err
	}

	return &admin, nil
}

// credentialsOutputDir is the directory generated bootstrap credentials are
// persisted to (mode 0600). It is initialised from the configured database
// path directory in runServer.
var credentialsOutputDir string

// persistGeneratedCredential appends a generated credential to a 0600 file and
// returns the file path, so the secret is not written to stdout.
func persistGeneratedCredential(label, password string) (string, error) {
	dir := credentialsOutputDir
	if strings.TrimSpace(dir) == "" {
		if wd, err := os.Getwd(); err == nil {
			dir = wd
		} else {
			dir = "."
		}
	}
	path := filepath.Join(dir, "generated-credentials.txt")
	file, err := os.OpenFile(path, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o600)
	if err != nil {
		return "", err
	}
	if _, err := fmt.Fprintf(file, "%s: %s\n", label, password); err != nil {
		_ = file.Close()
		return "", err
	}
	if err := file.Close(); err != nil {
		return "", err
	}
	return path, nil
}

// bootstrapPasswordStrengthError marks a bootstrap password that fails the
// configured strength policy. Boot seeding treats it as a warning and skips the
// affected user (an invalid password must never crash-loop a deployment), while
// explicit admin/CLI validation paths keep failing hard on it.
type bootstrapPasswordStrengthError struct {
	label string
	err   error
}

func (e *bootstrapPasswordStrengthError) Error() string {
	return fmt.Sprintf("password for %s does not meet security requirements: %v", e.label, e.err)
}

func (e *bootstrapPasswordStrengthError) Unwrap() error { return e.err }

func resolveBootstrapPassword(rawPassword string, validateStrength bool, label string, suppressGeneratedPasswordLog bool) (string, error) {
	if rawPassword == "random" {
		generatedPassword, genErr := generateRandomPassword()
		if genErr != nil {
			return "", fmt.Errorf("failed to generate random password for %s: %w", label, genErr)
		}
		if !suppressGeneratedPasswordLog {
			path, persistErr := persistGeneratedCredential(label, generatedPassword)
			if persistErr != nil {
				fmt.Printf("WARNING: failed to persist generated credentials for %s: %v\n", label, persistErr)
			} else {
				fmt.Printf("Generated credentials for %s written to %s (mode 0600)\n", label, path)
				fmt.Println("IMPORTANT: Save this password securely; it will not be shown again.")
			}
		}
		return generatedPassword, nil
	}

	if strings.HasPrefix(rawPassword, "hashed_") {
		return rawPassword, nil
	}

	if validateStrength {
		if err := validatePasswordStrength(rawPassword); err != nil {
			return "", &bootstrapPasswordStrengthError{label: label, err: err}
		}
	}

	return rawPassword, nil
}

// applyBootstrapTwoFactor pre-configures TOTP two-factor authentication for a
// bootstrap user. When a secret is declared it is normalized, stored and 2FA is
// enabled so the existing login enforcement (TOTP or recovery code) applies.
// Rotating the secret invalidates previously issued recovery codes; declared
// recovery codes are (bcrypt-)seeded when the user has no unused codes left, so
// repeated bootstrap runs remain idempotent.
func applyBootstrapTwoFactor(DB *gorm.DB, user *database.User, spec bootstrapUserSpec) error {
	if user == nil || strings.TrimSpace(spec.TwoFactorSecret) == "" {
		return nil
	}

	normalized, err := userapi.NormalizeTOTPSecret(spec.TwoFactorSecret)
	if err != nil {
		return fmt.Errorf("%s: invalid two_factor_secret: %w", spec.Label, err)
	}

	if !user.TwoFactorEnabled || user.TwoFactorSecret != normalized {
		user.TwoFactorEnabled = true
		user.TwoFactorSecret = normalized
		if err := DB.Save(user).Error; err != nil {
			return fmt.Errorf("failed to enable two-factor authentication for %s: %w", spec.Label, err)
		}
		if err := DB.Where("user_id = ?", user.ID).Delete(&database.TwoFactorRecoveryCode{}).Error; err != nil {
			return fmt.Errorf("failed to reset two-factor recovery codes for %s: %w", spec.Label, err)
		}
		fmt.Printf("Enabled two-factor authentication for %s\n", spec.Label)
	}

	if len(spec.TwoFactorRecoveryCodes) == 0 {
		return nil
	}

	var unusedCodes int64
	if err := DB.Model(&database.TwoFactorRecoveryCode{}).
		Where("user_id = ? AND used_at IS NULL", user.ID).
		Count(&unusedCodes).Error; err != nil {
		return fmt.Errorf("failed to inspect two-factor recovery codes for %s: %w", spec.Label, err)
	}
	if unusedCodes > 0 {
		return nil
	}

	seeded := 0
	for _, code := range spec.TwoFactorRecoveryCodes {
		code = strings.TrimSpace(code)
		if code == "" {
			continue
		}
		hashedCode, err := bcrypt.GenerateFromPassword([]byte(code), bcrypt.DefaultCost)
		if err != nil {
			return fmt.Errorf("failed to hash two-factor recovery code for %s: %w", spec.Label, err)
		}
		recoveryCode := database.TwoFactorRecoveryCode{
			UserId:   user.ID,
			CodeHash: string(hashedCode),
		}
		if err := DB.Create(&recoveryCode).Error; err != nil {
			return fmt.Errorf("failed to seed two-factor recovery code for %s: %w", spec.Label, err)
		}
		seeded++
	}
	if seeded > 0 {
		fmt.Printf("Seeded %d pre-configured two-factor recovery code(s) for %s\n", seeded, spec.Label)
	}

	return nil
}

func ensureBootstrapUser(DB *gorm.DB, spec bootstrapUserSpec) (*database.User, error) {
	username, rawPassword, err := parseCredentials(spec.Credentials, spec.Label)
	if err != nil {
		return nil, err
	}

	// The declared plaintext password is only persisted when the account is
	// created (or, for the singleton admin, when its stored hash is unusable):
	// CreateUser and ensureSingletonAdminUser never overwrite a usable password.
	// Enforcing the strength policy on a declaration that will be discarded
	// would let a legacy account whose password predates the policy crash the
	// boot seed on the next config change - the seed re-runs for a changed
	// payload, so every declared user is re-checked even though nothing is
	// written. Validate only the password that is actually going to be stored.
	validateStrength := spec.ValidateStrength
	if validateStrength {
		applies, err := bootstrapPasswordWillBeStored(DB, username, spec.SingletonAdmin)
		if err != nil {
			return nil, fmt.Errorf("%s: %w", spec.Label, err)
		}
		validateStrength = applies
	}

	password, err := resolveBootstrapPassword(rawPassword, validateStrength, spec.Label, spec.SuppressGeneratedPasswordLog)
	if err != nil {
		if strengthErr, ok := err.(*bootstrapPasswordStrengthError); ok {
			// A password that fails the strength policy must not crash-loop the
			// deployment: warn, skip this single user and keep booting. Existing
			// users are never touched here (strength validation only applies to a
			// password that would actually be written), so fixing the configured
			// password and redeploying is enough.
			fmt.Printf("WARNING: skipping bootstrap user %s: the configured password does not meet the security requirements (%v); the user is left untouched. Fix the configured password and redeploy.\n", spec.Label, strengthErr.err)
			return nil, nil
		}
		return nil, err
	}

	if spec.SingletonAdmin {
		admin, err := ensureSingletonAdminUser(DB, password, spec.IsAutomated)
		if err != nil {
			return nil, err
		}
		// The email is the key the OIDC/Google path matches on (ci#1111), so the
		// singleton admin must carry the configured one instead of a generated
		// placeholder - otherwise the password account and the Google login can
		// never converge on the same row. The identity link itself is written by
		// the caller, which owns the duplicate report.
		if email := database.NormalizeEmail(spec.Email); email != "" && !strings.EqualFold(strings.TrimSpace(admin.Email), email) {
			var owner database.User
			switch ownerErr := DB.First(&owner, "lower(email) = ? AND id <> ?", email, admin.ID).Error; {
			case ownerErr == nil:
				// Forked deployment: another row already owns the address. Never
				// steal it, never merge - only flag it.
				fmt.Printf("WARNING: bootstrap admin email %q is already used by %q (user %s); leaving both accounts untouched, resolve the duplicate identity manually\n",
					email, owner.Username, owner.UUID)
			case errors.Is(ownerErr, gorm.ErrRecordNotFound):
				if err := DB.Model(&database.User{}).Where("id = ?", admin.ID).Update("email", email).Error; err != nil {
					return nil, fmt.Errorf("failed to set email for %s: %w", spec.Label, err)
				}
				admin.Email = email
			default:
				return nil, ownerErr
			}
		}
		if err := applyBootstrapTwoFactor(DB, admin, spec); err != nil {
			return nil, err
		}
		return admin, nil
	}

	var user *database.User
	if strings.HasPrefix(password, "hashed_") {
		hashedPassword := strings.TrimPrefix(password, "hashed_")
		err, user = util.CreateUserPwPreHashed(DB, username, hashedPassword, spec.IsAdmin)
	} else {
		err, user = util.CreateUser(DB, username, password, spec.IsAdmin)
	}
	if err != nil {
		return nil, err
	}

	if spec.IsAutomated && user != nil && !user.IsAutomated {
		user.IsAutomated = true
		DB.Save(user)
	}

	if user != nil {
		email := strings.TrimSpace(spec.Email)
		if email != "" && user.Email != email {
			user.Email = email
			if err := DB.Save(user).Error; err != nil {
				return nil, fmt.Errorf("failed to update email for %s: %w", spec.Label, err)
			}
		}
		if err := applyBootstrapTwoFactor(DB, user, spec); err != nil {
			return nil, err
		}
	}

	return user, nil
}

func ServerCli() *cli.Command {
	cmd := &cli.Command{
		Name:  "server",
		Usage: "start the Open Chat server",
		Flags: GetServerFlags(),
		Action: func(ctx context.Context, c *cli.Command) error {
			return runServer(ctx, c)
		},
	}

	return cmd
}

// runServer hosts the Open Chat API (and optional embedded worker) until the
// context is cancelled or the listener fails. It is shared by the interactive
// `server` command and the OS service entrypoint (`service run`).
func runServer(ctx context.Context, c *cli.Command) error {
	listener, err := reserveServerListener(c.String("host"), c.Uint16("port"))
	if err != nil {
		return err
	}
	defer listener.Close()

	credentialsOutputDir = filepath.Dir(c.String("db-path"))

	integrations.EnsureLoaded()
	integrationhost.Install()
	msgmate.EnsureExternalToolsRegistered()
	database.RegisterExternalModels(integrations.AdditionalModels()...)
	for _, migration := range integrations.AdditionalMigrations() {
		database.RegisterExternalMigrations(database.FunctionMigration{
			Name: migration.Name,
			Run:  migration.Run,
		})
	}

	runtimeValues := map[string]runtimecfg.Value{
		"DB_BACKEND":              {Value: c.String("db-backend"), Sensitive: false},
		"DB_PATH":                 {Value: c.String("db-path"), Sensitive: false},
		"DEBUG":                   {Value: fmt.Sprintf("%t", c.Bool("debug")), Sensitive: false},
		"SETUP_TEST_USERS":        {Value: fmt.Sprintf("%t", c.Bool("setup-test-users")), Sensitive: false},
		"RESET_DB":                {Value: fmt.Sprintf("%t", c.Bool("reset-db")), Sensitive: false},
		"HOST":                    {Value: advertisedHost(c.String("host")), Sensitive: false},
		"PORT":                    {Value: fmt.Sprintf("%d", c.Uint16("port")), Sensitive: false},
		"ROOT_CREDENTIALS":        {Value: c.String("root-credentials"), Sensitive: true},
		"DEFAULT_BOT_CREDENTIALS": {Value: c.String("default-bot"), Sensitive: true},
		"CREATE_EXTRA_USER":       {Value: strings.Join(c.StringSlice("create-extra-user"), ","), Sensitive: true},
		"CREATE_EXTRA_BOT":        {Value: strings.Join(c.StringSlice("create-extra-bot"), ","), Sensitive: true},
		"ADD_BOT_FROM_CONFIG":     {Value: strings.Join(c.StringSlice("add-bot-from-config"), ","), Sensitive: false},
		"ADD_SSH_KEYS_FROM_CONFIG": {
			Value:     strings.Join(c.StringSlice("add-ssh-keys-from-config"), ","),
			Sensitive: true,
		},
		"ADD_SSH_SERVERS_FROM_CONFIG": {
			Value:     strings.Join(c.StringSlice("add-ssh-servers-from-config"), ","),
			Sensitive: true,
		},
		"ADD_SSH_KEY_GRANTS_FROM_CONFIG": {
			Value:     strings.Join(c.StringSlice("add-ssh-key-grants-from-config"), ","),
			Sensitive: false,
		},
		"ADD_SSH_SERVER_GRANTS_FROM_CONFIG": {
			Value:     strings.Join(c.StringSlice("add-ssh-server-grants-from-config"), ","),
			Sensitive: false,
		},
		"ADD_SSH_DEFAULT_OWNER": {
			Value:     strings.Join(c.StringSlice("add-ssh-default-owner"), ","),
			Sensitive: false,
		},
		"EXTRA_MODELS_JSON": {Value: c.String("extra-models-json"), Sensitive: false},
		"FRONTEND_PROXY":    {Value: c.String("frontend-proxy"), Sensitive: false},
		"START_WORKER":      {Value: fmt.Sprintf("%t", c.Bool("start-worker")), Sensitive: false},
		"ASYNQ_CONCURRENCY": {Value: fmt.Sprintf("%d", c.Int("asynq-concurrency")), Sensitive: false},
		"DB_SKIP_MIGRATIONS": {
			Value:     fmt.Sprintf("%t", c.Bool("skip-migrations")),
			Sensitive: false,
		},
		"WORKER_SCHEDULER": {
			Value:     fmt.Sprintf("%t", c.Bool("run-scheduler")),
			Sensitive: false,
		},
		"SIGNUP_REQUIRES_ADMIN_APPROVAL": {
			Value:     fmt.Sprintf("%t", c.Bool("signup-requires-admin-approval")),
			Sensitive: false,
		},
		"CORS_ALLOWED_ORIGINS":              {Value: c.String("cors-allowed-origins"), Sensitive: false},
		"PUBLIC_BASE_URL":                   {Value: c.String("public-base-url"), Sensitive: false},
		"BROWSER_TOKEN_TTL_SECONDS":         {Value: fmt.Sprintf("%d", c.Int("browser-token-ttl-seconds")), Sensitive: false},
		"BROWSER_TOKEN_MAX_TTL_SECONDS":     {Value: fmt.Sprintf("%d", c.Int("browser-token-max-ttl-seconds")), Sensitive: false},
		"BROWSER_TOKEN_MAX_ACTIVE_PER_USER": {Value: fmt.Sprintf("%d", c.Int("browser-token-max-active-per-user")), Sensitive: false},
		"REDIS_URL":                         {Value: c.String("redis-url"), Sensitive: true},
		"REDIS_MODE":                        {Value: c.String("redis-mode"), Sensitive: false},
		"REDIS_ADDR":                        {Value: c.String("redis-addr"), Sensitive: false},
		"REDIS_PASSWORD":                    {Value: c.String("redis-password"), Sensitive: true},
		"REDIS_DB":                          {Value: fmt.Sprintf("%d", c.Int("redis-db")), Sensitive: false},
		"OPENAI_API_KEY":                    {Value: os.Getenv("OPENAI_API_KEY"), Sensitive: true},
		"ANTHROPIC_API_KEY":                 {Value: os.Getenv("ANTHROPIC_API_KEY"), Sensitive: true},
		"ANTHROPIC_API_HOST":                {Value: os.Getenv("ANTHROPIC_API_HOST"), Sensitive: true},
		"DEEPINFRA_API_KEY":                 {Value: os.Getenv("DEEPINFRA_API_KEY"), Sensitive: true},
		"GROQ_API_KEY":                      {Value: os.Getenv("GROQ_API_KEY"), Sensitive: true},
		"LITELLM_API_KEY":                   {Value: os.Getenv("LITELLM_API_KEY"), Sensitive: true},
		"LITELLM_API_HOST":                  {Value: os.Getenv("LITELLM_API_HOST"), Sensitive: true},
		"MSGMATE_CLUSTER_API_KEY":           {Value: os.Getenv("MSGMATE_CLUSTER_API_KEY"), Sensitive: true},
		"MSGMATE_CLUSTER_HOST":              {Value: os.Getenv("MSGMATE_CLUSTER_HOST"), Sensitive: true},
		"OPENROUTER_API_KEY":                {Value: os.Getenv("OPENROUTER_API_KEY"), Sensitive: true},
		"IONOS_API_KEY":                     {Value: os.Getenv("IONOS_API_KEY"), Sensitive: true},
		"OPEN_CHAT_SEAL_KEY":                {Value: os.Getenv("OPEN_CHAT_SEAL_KEY"), Sensitive: true},
		"OPEN_CHAT_DEPLOYMENT_TYPE":         {Value: os.Getenv("OPEN_CHAT_DEPLOYMENT_TYPE"), Sensitive: false},
		"MOBILE_ROUTE_API_WS_TO_UPSTREAM": {
			Value:     os.Getenv("MOBILE_ROUTE_API_WS_TO_UPSTREAM"),
			Sensitive: false,
		},
		"MOBILE_UPSTREAM_URL": {
			Value:     os.Getenv("MOBILE_UPSTREAM_URL"),
			Sensitive: false,
		},
		"MOBILE_API_CACHE_ENABLED": {
			Value:     os.Getenv("MOBILE_API_CACHE_ENABLED"),
			Sensitive: false,
		},
		"MOBILE_API_CACHE_TTL_SECONDS": {
			Value:     os.Getenv("MOBILE_API_CACHE_TTL_SECONDS"),
			Sensitive: false,
		},
		"MOBILE_API_CACHE_MAX_BODY_BYTES": {
			Value:     os.Getenv("MOBILE_API_CACHE_MAX_BODY_BYTES"),
			Sensitive: false,
		},
		"MOBILE_API_CACHE_MAX_ROWS": {
			Value:     os.Getenv("MOBILE_API_CACHE_MAX_ROWS"),
			Sensitive: false,
		},
	}

	for _, decl := range integrations.RuntimeEnvDeclarations() {
		if _, exists := runtimeValues[decl.Key]; exists {
			continue
		}
		runtimeValues[decl.Key] = runtimecfg.Value{
			Value:     os.Getenv(decl.Key),
			Sensitive: decl.Sensitive,
		}
	}

	// Mirror the providers registered by the deployment into the runtime config
	// so that a `<NAME>_API_KEY` / `<NAME>_API_HOST` value inherited from the
	// environment (or from the open-chat config `env:` block) reaches the
	// provider registry exactly like a built-in provider's key (ci#1208). The
	// built-in variables are declared above; custom ones are discovered because
	// their names are not known in advance.
	registry := providerregistry.Default()
	customProviders := registry.CustomProviders()
	mirrorEnv := func(key string) {
		if key == "" {
			return
		}
		if _, exists := runtimeValues[key]; exists {
			return
		}
		if value := os.Getenv(key); value != "" {
			runtimeValues[key] = runtimecfg.Value{Value: value, Sensitive: true}
		}
	}
	for _, name := range registry.Names() {
		provider, ok := registry.Lookup(name)
		if !ok {
			continue
		}
		mirrorEnv(provider.APIKeyEnv)
		mirrorEnv(provider.HostEnv)
		// The older `<NAME>_HOST_URL` spelling is honoured too, so a deployment
		// that already exports it (e.g. OPENAI_HOST_URL) reaches the registry
		// the same way as `<NAME>_API_HOST` (ci#1208).
		for _, alias := range provider.HostEnvAliases {
			mirrorEnv(alias)
		}
	}

	runtimecfg.SetAll(runtimeValues)

	if len(customProviders) > 0 {
		names := make([]string, 0, len(customProviders))
		for _, provider := range customProviders {
			names = append(names, provider.Name)
		}
		// Never log key or host values, only which providers were registered.
		logging.Infof("Registered custom model providers: %s", strings.Join(names, ", "))
	}

	redisRuntime, err := resolveRedisRuntime(c)
	if err != nil {
		return err
	}
	defer redisRuntime.Cleanup()
	if redisRuntime.Mode == queue.RedisModeEmbedded {
		if redisRuntime.FallbackReason != nil {
			logging.Errorf("External redis unavailable (%v); started embedded redis at %s", redisRuntime.FallbackReason, redisRuntime.Address)
		} else {
			logging.Infof("Started embedded redis at %s", redisRuntime.Address)
		}
	} else {
		logging.Infof("Using external redis at %s", redisRuntime.Address)
	}

	queueClient := asynq.NewClient(redisRuntime.ConnOpt)
	defer queueClient.Close()

	queueInspector := asynq.NewInspector(redisRuntime.ConnOpt)
	// ci#724: publish the queue handles process-wide so in-turn tools that have
	// no request scope (eg the scheduling tool) can enqueue future work.
	workqueue.SetGlobalQueueHandles(queueClient, queueInspector)
	asynqUIHandler := asynqmon.New(asynqmon.Options{
		RootPath:     "/admin/asynq/ui",
		RedisConnOpt: redisRuntime.ConnOpt,
		ReadOnly:     false,
	})
	defer asynqUIHandler.Close()

	DB := database.SetupDatabase(database.DBConfig{
		Backend:        c.String("db-backend"),
		FilePath:       c.String("db-path"),
		Debug:          c.Bool("debug"),
		ResetDB:        c.Bool("reset-db"),
		SkipMigrations: c.Bool("skip-migrations"),
	})
	database.SetGlobalDB(DB)

	// Expired sessions are rejected by the auth middleware but never removed, so
	// the sessions table only grows. Sweep them on an interval from the server
	// process (ci#729 follow-up); OPEN_CHAT_SESSION_SWEEP_INTERVAL tunes it.
	if sweepInterval := database.SessionSweepInterval(); sweepInterval > 0 {
		logging.Infof("Sweeping expired sessions every %s", sweepInterval)
		defer database.StartSessionSweeper(DB, sweepInterval)()
	} else {
		logging.Infof("Expired session sweeping disabled (%s=off)", database.SessionSweepIntervalEnv)
	}

	// ci#1101: a coder TUI that runs over a local ssh link reports the link's
	// liveness; when the link ends (cleanly or by lease expiry) the interaction
	// it drove is stopped instead of running on headless.
	logging.Infof("Sweeping local-link leases every %s (grace %s)", chats.DefaultLocalLinkSweepInterval, chats.DefaultLocalLinkGrace)
	defer chats.StartLocalLinkLeaseSweeper(DB, queueInspector, chats.DefaultLocalLinkSweepInterval)()

	// Abandoned streaming snapshots are swept here instead of inside the
	// streaming GET, which used to issue a DELETE on every request (ci#1284).
	logging.Infof("Sweeping abandoned streaming snapshots every %s", msgmate.DefaultStreamingSnapshotSweepInterval)
	defer msgmate.StartStreamingSnapshotSweeper(msgmate.DefaultStreamingSnapshotSweepInterval)()

	// Message history is the bulk of the SQLite volume and nothing ever removed
	// it. Prune it off the request path on an interval, keeping a window plus a
	// per-chat hot floor (ci#850 retention/archival);
	// OPEN_CHAT_MESSAGE_RETENTION_WINDOW/INTERVAL/BATCH_SIZE tune it.
	retentionPolicy := database.DefaultMessageRetentionPolicy()
	if retentionInterval := database.MessageRetentionInterval(); retentionInterval > 0 && retentionPolicy.Window > 0 {
		logging.Infof("Pruning messages older than %s (keeping the newest %d per chat) every %s in batches of %d",
			retentionPolicy.Window, retentionPolicy.HotFloorPerChat, retentionInterval, retentionPolicy.BatchSize)
		defer database.StartMessageRetentionSweeper(DB, retentionInterval, retentionPolicy)()
	} else {
		logging.Infof("Message retention pruning disabled (%s=off)", database.MessageRetentionWindowEnv)
	}

	if err := runStartupBootstrapDBStep(ctx, "seed-model-configs", func() error {
		return database.SeedModelConfigs(DB)
	}); err != nil {
		return err
	}

	if c.Bool("setup-test-users") {
		database.SetupTestUsers(DB)
	}

	// ci#1234: the base URL below is what the queue worker dials for every async
	// bot turn and what integrations compose the tool-bridge URL from. Deriving it
	// from an empty bind address used to yield the legal-but-undialable
	// "http://:1984": the server listened fine on ":1984" while every tool call
	// (typed GitHub tools included) died in the integration bridge as a deadline
	// exceeded. The bind address staying empty is legitimate (bind all
	// interfaces), the *advertised* address never may be.
	fullHost := fmt.Sprintf("http://%s:%d", advertisedHost(c.String("host")), c.Uint16("port"))
	if err := workqueue.ValidateAdvertisedBaseURL(fullHost); err != nil {
		return err
	}
	if c.String("host") == "" {
		logging.Warnf("server: --host (HOST) is empty, binding all interfaces; advertising %s as the internal backend base URL. Set --host (HOST) or --public-base-url (PUBLIC_BASE_URL) explicitly to avoid an empty tool-bridge host (ci#1234)", fullHost)
	}
	if public := runtimecfg.PublicBaseURL(); public != "" {
		if err := workqueue.ValidateAdvertisedBaseURL(public); err != nil {
			return err
		}
	}
	sessionCookieDomain := normalizeSessionCookieDomain(c.String("host"))

	// Initialize HTTP server and websocket handler.
	s, ch, _, err := server.BackendServer(
		DB,
		queueClient,
		queueInspector,
		asynqUIHandler,
		c.String("host"),
		c.Uint16("port"),
		c.Bool("debug"),
		c.String("frontend-proxy"),
		sessionCookieDomain,
		c.Bool("signup-requires-admin-approval"),
	)
	if err != nil {
		return err
	}

	fmt.Printf("Starting server on %s\n", fullHost)
	fmt.Printf("Find API reference at %s/reference\n", fullHost)

	openChatBootstrap := runtimecfg.GetOpenChatBootstrap()

	rootCredentials, err := resolveRootCredentials(c, openChatBootstrap.UserSpecs)
	if err != nil {
		return err
	}

	adminUser, err := ensureBootstrapUserWithBusyRetry(ctx, "root-credentials", DB, bootstrapUserSpec{
		Label:            "root-credentials",
		Credentials:      rootCredentials,
		Email:            c.String("admin-email"),
		IsAdmin:          true,
		SingletonAdmin:   true,
		ValidateStrength: !c.Bool("debug"),
	})
	if err != nil {
		return err
	}

	// ci#1111: pin the singleton admin to a stable identity so a later
	// OIDC/Google login for the same person binds to this row instead of
	// provisioning a second admin. Never fatal: a duplicate or an occupied
	// binding is reported here and must not keep the server down.
	if adminUser != nil {
		if adminEmail := database.NormalizeEmail(c.String("admin-email")); adminEmail == "" {
			fmt.Printf("INFO: no admin email configured (ADMIN_EMAIL/--admin-email); the admin account cannot be pre-linked to an identity-provider login\n")
		} else if _, linkErr := database.EnsureBootstrapAdminIdentity(DB, adminUser.ID, adminEmail); linkErr != nil {
			fmt.Printf("WARNING: could not pin the admin identity to %q: %v\n", adminEmail, linkErr)
		}
		flagDuplicateAdminAccounts(DB)
	}

	botUser, err := ensureBootstrapUserWithBusyRetry(ctx, "default-bot", DB, bootstrapUserSpec{
		Label:            "default-bot",
		Credentials:      c.String("default-bot"),
		IsAdmin:          false,
		IsAutomated:      true,
		ValidateStrength: !c.Bool("debug"),
	})
	if err != nil {
		return err
	}

	for i, extra := range c.StringSlice("create-extra-user") {
		if strings.TrimSpace(extra) == "" {
			continue
		}
		extraLabel := fmt.Sprintf("create-extra-user[%d]", i)
		if _, err := ensureBootstrapUserWithBusyRetry(ctx, extraLabel, DB, bootstrapUserSpec{
			Label:            extraLabel,
			Credentials:      extra,
			IsAdmin:          false,
			ValidateStrength: !c.Bool("debug"),
		}); err != nil {
			return err
		}
	}

	for i, extra := range c.StringSlice("create-extra-bot") {
		if strings.TrimSpace(extra) == "" {
			continue
		}
		extraLabel := fmt.Sprintf("create-extra-bot[%d]", i)
		if _, err := ensureBootstrapUserWithBusyRetry(ctx, extraLabel, DB, bootstrapUserSpec{
			Label:            extraLabel,
			Credentials:      extra,
			IsAdmin:          false,
			IsAutomated:      true,
			ValidateStrength: !c.Bool("debug"),
		}); err != nil {
			return err
		}
	}

	userSpecs := append([]string{}, openChatBootstrap.UserSpecs...)
	if err := runStartupBootstrapSeedOnce(ctx, DB, "bootstrap.users", userSpecs, func() error {
		return applyUserBootstrapConfigFiles(DB, userSpecs, !c.Bool("debug"))
	}); err != nil {
		return err
	}

	// Integration-provided bootstrap bots are materialised before the declared
	// bot configs: a declared bot may define itself from one of them via
	// implement_from_bot, so the referenced bot has to exist in the same startup
	// pass. The in-memory declarations are also handed to the bot-config seed,
	// which resolves the reference without re-reading integration state.
	integrationBotDecls := integrations.BotBootstrapDeclarations()
	integrationBotConfigs := make([]botBootstrapConfig, 0, len(integrationBotDecls))
	inheritableBotConfigs := make([]InheritableBotConfig, 0, len(integrationBotDecls))
	for _, decl := range integrationBotDecls {
		integrationBotConfigs = append(integrationBotConfigs, decl.Config)
		inheritableBotConfigs = append(inheritableBotConfigs, InheritableBotConfig{
			IntegrationName: decl.IntegrationName,
			Index:           decl.Index,
			Config:          decl.Config,
		})
	}
	if err := runStartupBootstrapDBStep(ctx, "integration-bot-bootstrap", func() error {
		for _, decl := range integrationBotDecls {
			sourcePrefix := fmt.Sprintf("integration:%s.bot_bootstrap_configs[%d]", decl.IntegrationName, decl.Index)
			if err := applyIntegrationBotBootstrapConfigs(DB, sourcePrefix, []botBootstrapConfig{decl.Config}, !c.Bool("debug")); err != nil {
				return err
			}
		}
		return nil
	}); err != nil {
		return err
	}

	botSpecs := append([]string{}, c.StringSlice("add-bot-from-config")...)
	botSpecs = append(botSpecs, openChatBootstrap.BotSpecs...)
	if err := runStartupBootstrapSeedOnce(ctx, DB, "add-bot-from-config", botSpecs, func() error {
		return applyBotBootstrapConfigFilesWithInheritance(DB, botSpecs, !c.Bool("debug"), inheritableBotConfigs)
	}); err != nil {
		return err
	}

	sshDefaultOwners := append([]string{}, c.StringSlice("add-ssh-default-owner")...)
	sshDefaultOwners = append(sshDefaultOwners, openChatBootstrap.SSHDefaultOwners...)
	sshKeySpecs := append([]string{}, c.StringSlice("add-ssh-keys-from-config")...)
	sshKeySpecs = append(sshKeySpecs, openChatBootstrap.SSHKeySpecs...)
	sshServerSpecs := append([]string{}, c.StringSlice("add-ssh-servers-from-config")...)
	sshServerSpecs = append(sshServerSpecs, openChatBootstrap.SSHServerSpecs...)
	sshKeyGrantSpecs := append([]string{}, c.StringSlice("add-ssh-key-grants-from-config")...)
	sshKeyGrantSpecs = append(sshKeyGrantSpecs, openChatBootstrap.SSHKeyGrantSpecs...)
	sshServerGrantSpecs := append([]string{}, c.StringSlice("add-ssh-server-grants-from-config")...)
	sshServerGrantSpecs = append(sshServerGrantSpecs, openChatBootstrap.SSHServerGrantSpecs...)
	if err := runStartupBootstrapDBStep(ctx, "add-ssh-from-config", func() error {
		return applySSHBootstrapSources(DB, adminUser.Username, sshDefaultOwners, sshKeySpecs, sshServerSpecs, sshKeyGrantSpecs, sshServerGrantSpecs)
	}); err != nil {
		return err
	}

	// Declared sandboxes are upserted (and their SSH server records registered)
	// before the opencode/git bootstrap so a git workspace can bind to a
	// declared template sandbox in this same startup pass.
	msgmateSandboxesDefaultOwners := append([]string{}, openChatBootstrap.MsgmateSandboxesDefaultOwners...)
	msgmateSandboxesSpecs := append([]string{}, openChatBootstrap.MsgmateSandboxesSpecs...)
	if err := runStartupBootstrapDBStep(ctx, "add-msgmate-sandboxes-from-config", func() error {
		return applyMsgmateSandboxesBootstrapSources(DB, adminUser.Username, msgmateSandboxesDefaultOwners, msgmateSandboxesSpecs)
	}); err != nil {
		return err
	}

	if err := runStartupBootstrapDBStep(ctx, "opencode-bootstrap", func() error {
		return applyOpencodeBootstrapSources(DB, adminUser.Username, openChatBootstrap.OpencodeDefaultOwners, openChatBootstrap.OpencodeProjectSpecs)
	}); err != nil {
		return err
	}

	gitDefaultOwners := append([]string{}, openChatBootstrap.GitDefaultOwners...)
	gitTokenSpecs := append([]string{}, openChatBootstrap.GitTokenSpecs...)
	gitRepositorySpecs := append([]string{}, openChatBootstrap.GitRepositorySpecs...)
	gitWorkspaceSpecs := append([]string{}, openChatBootstrap.GitWorkspaceSpecs...)
	gitWorkspaceGrantSpecs := append([]string{}, openChatBootstrap.GitWorkspaceGrantSpecs...)
	gitTriggerSpecs := append([]string{}, openChatBootstrap.GitTriggerSpecs...)
	if err := runStartupBootstrapDBStep(ctx, "git-bootstrap", func() error {
		return applyGitBootstrapSources(DB, adminUser.Username, gitDefaultOwners, gitTokenSpecs, gitRepositorySpecs, gitWorkspaceSpecs, gitWorkspaceGrantSpecs, gitTriggerSpecs)
	}); err != nil {
		return err
	}

	mcpDefaultOwners := append([]string{}, openChatBootstrap.MCPDefaultOwners...)
	mcpServerSpecs := append([]string{}, openChatBootstrap.MCPServerSpecs...)
	if err := runStartupBootstrapDBStep(ctx, "mcp-bootstrap", func() error {
		return applyMCPBootstrapSources(DB, adminUser.Username, mcpDefaultOwners, mcpServerSpecs)
	}); err != nil {
		return err
	}

	if err := runStartupBootstrapDBStep(ctx, "kubernetes-bootstrap", func() error {
		return applyKubernetesBootstrapSources(DB, adminUser.Username)
	}); err != nil {
		return err
	}

	// Integration-owned bootstrap hooks. New integrations declare
	// Definition.Bootstrap instead of adding core bootstrap files/build tags.
	if err := runStartupBootstrapDBStep(ctx, "integration-bootstrap-hooks", func() error {
		return applyIntegrationBootstrapHooks(ctx, DB, adminUser.Username)
	}); err != nil {
		return err
	}

	var providerSyncResult database.DefaultBotProviderKeySyncResult
	if err := runStartupBootstrapDBStep(ctx, "default-bot-provider-key-sync", func() error {
		var syncErr error
		providerSyncResult, syncErr = database.SyncDefaultBotModelsByProviderKeys(DB, botUser.Name)
		return syncErr
	}); err != nil {
		return err
	}
	logging.Debugf(
		"Synced default bot provider-key model access bot=%s assigned=%d unassigned=%d skipped_unmanaged=%d skipped_invalid=%d",
		botUser.Name,
		providerSyncResult.Assigned,
		providerSyncResult.Unassigned,
		providerSyncResult.SkippedUnmanaged,
		providerSyncResult.SkippedInvalid,
	)
	if err := runStartupBootstrapDBStep(ctx, "inherit-default-model-access", func() error {
		return syncBotsInheritingDefaultModelAccess(DB, botUser.Name, integrationBotConfigs)
	}); err != nil {
		return err
	}

	if err := runStartupBootstrapDBStep(ctx, "sync-automated-bot-profiles", func() error {
		return msgmate.SyncAutomatedBotProfiles(DB)
	}); err != nil {
		return err
	}
	if err := runStartupBootstrapDBStep(ctx, "setup-base-connections", func() error {
		return server.SetupBaseConnections(DB, adminUser.ID, botUser.ID)
	}); err != nil {
		return err
	}

	var workerServer *asynq.Server
	if c.Bool("start-worker") {
		workerServer = asynq.NewServer(
			redisRuntime.ConnOpt,
			asynq.Config{
				Concurrency: int(c.Int("asynq-concurrency")),
				Queues: map[string]int{
					queue.QueueDefault: 1,
				},
				ErrorHandler: queue.BotReplyTerminalDrain(DB),
			},
		)

		processor := &queue.Processor{
			DB:          DB,
			BackendHost: fullHost,
			WSHandler:   ch,
		}
		if workerErr := workerServer.Start(processor.NewServeMux()); workerErr != nil {
			return fmt.Errorf("embedded asynq worker failed to start: %w", workerErr)
		}
		logging.Infof("Started embedded asynq worker with concurrency=%d", c.Int("asynq-concurrency"))
	}

	if c.Bool("run-scheduler") {
		integrationScheduler, err := queue.StartIntegrationSchedulers(redisRuntime.ConnOpt)
		if err != nil {
			return err
		}
		if integrationScheduler != nil {
			defer integrationScheduler.Shutdown()
		}
		// ci#747 (RC1, depends on ci#744): seed the declarative self-message
		// schedules (OPEN_CHAT_SELF_MESSAGE_SCHEDULES) in the same single-owner
		// gate as the integration scheduler, so a configured actor re-fires its
		// own loop instead of idling until a human re-dispatches it. The runtime
		// is a no-op (nil, nil) when nothing is configured.
		//
		// ci#744 / ci#785: self-messaging is an optional convenience on top of the
		// queue scheduler, so it is armed exactly once here and *never* fatally. A
		// deployment that does not know the configured bot (a fresh CI database
		// where the bot user was never seeded, a renamed user, a bot without a
		// chat) must keep serving: the runtime logs the degraded schedule and
		// keeps reconciling, so a bot seeded later self-resumes on the next tick.
		// r57 shipped a second, unconditional start whose `if err != nil { return
		// err }` aborted the boot of every GitHub Actions deployment; that
		// duplicate is why the backend never opened port 1984. Do not re-add a
		// second start (see TestServerBootArmsSelfMessageSchedules).
		selfMessageRuntime, selfErr := msgmate.StartSelfMessageRuntime(ctx, DB, queueClient, queueInspector)
		switch {
		case selfErr != nil:
			logging.Errorf("self-message schedules disabled, idle interactions will not self-resume: %v", selfErr)
		case selfMessageRuntime != nil:
			defer selfMessageRuntime.Shutdown()
			logging.Infof("Armed the self-message schedules (ci#744); idle interactions now self-resume")
		default:
			logging.Infof("No self-message schedules configured (%s unset)", msgmate.SelfMessageScheduleEnvVar)

		}
	} else {
		logging.Infof("Integration scheduler disabled (run-scheduler=false); another process must own it")
	}

	// ci#747 RC1/RC2/RC3 belt-and-braces: the self-message scheduler and the
	// bounded tool-retry/turn-cap continuation are the recovery mechanisms that
	// keep the lead (and tracked workers) driving an interaction forward when a
	// provider or sandbox degrades. They are:
	//   - RC1: declarative self-message schedules (OPEN_CHAT_SELF_MESSAGE_SCHEDULES)
	//     armed above, so an idle interaction re-fires itself on the next interval;
	//   - RC2: a failed-tool-call cap that still emits the partial summary+blocker
	//     and enqueues one bot:reply continuation instead of ending the turn as a
	//     terminal failure;
	//   - RC3: bounded automatic retry/backoff on 402/429/5xx and on workspace
	//     saturation, so a provider or key-limit outage never leaves an agent stuck
	//     `waiting` with no visible re-dispatch.
	// Deliberately none of these can abort this server: a scheduled bot that is
	// unknown in a fresh CI database, a degraded provider and a saturated workspace
	// all degrade to the same log-and-keep-serving loop, and PR CI validates the
	// wiring (backend/cmd/self_message_wiring_test.go).

	serverErrCh := make(chan error, 1)
	go func() {
		err := s.Serve(listener)
		if err != nil && !errors.Is(err, http.ErrServerClosed) {
			serverErrCh <- err
			return
		}
		serverErrCh <- nil
	}()

	signalCtx, stopSignals := signal.NotifyContext(ctx, os.Interrupt, syscall.SIGTERM)
	defer stopSignals()

	select {
	case err := <-serverErrCh:
		if err != nil {
			if workerServer != nil {
				workerServer.Shutdown()
			}
			return err
		}
	case <-signalCtx.Done():
		logging.Infof("Shutting down server (signal: %v)", signalCtx.Err())
		forceSigCh := make(chan os.Signal, 1)
		signal.Notify(forceSigCh, os.Interrupt)
		defer signal.Stop(forceSigCh)
		go func() {
			<-forceSigCh
			logging.Debugf("Received additional interrupt; forcing immediate exit")
			os.Exit(130)
		}()
		ch.Shutdown()
		shutdownCtx, cancelShutdown := context.WithTimeout(context.Background(), 15*time.Second)
		defer cancelShutdown()
		if err := s.Shutdown(shutdownCtx); err != nil {
			_ = s.Close()
			if workerServer != nil {
				workerServer.Shutdown()
			}
			return fmt.Errorf("server shutdown failed: %w", err)
		}
		if workerServer != nil {
			workerServer.Shutdown()
		}
		if err := <-serverErrCh; err != nil {
			return err
		}
	}

	return nil
}
