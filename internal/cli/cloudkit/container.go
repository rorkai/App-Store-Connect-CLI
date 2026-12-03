package cloudkit

import (
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"slices"
	"strconv"
	"strings"

	"github.com/peterbourgon/ff/v3/ffcli"

	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/asc"
	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/cli/shared"
	cloudkitcore "github.com/rudrankriyam/App-Store-Connect-CLI/internal/cloudkit"
)

// containerRead is one read-only command on a container's management API
// resource under /v1/database/teams/{teamId}/containers/{containerId}.
type containerRead struct {
	group       string
	name        string
	shortHelp   string
	longHelp    string
	environment bool
	// idFlag names the flag that selects one resource, if any.
	idFlag     string
	idHelp     string
	examples   []string
	redact     bool
	segments   func(environment, id string) []string
	tableModel func(raw json.RawMessage) ([]string, [][]string, error)
}

func containerGroupCommand(d *shared.Deps, name, shortHelp string, reads ...containerRead) *ffcli.Command {
	fs := d.NewFlagSet("cloudkit "+name, flag.ExitOnError)
	subcommands := make([]*ffcli.Command, 0, len(reads))
	var examples []string
	for _, read := range reads {
		subcommands = append(subcommands, containerReadCommand(d, read))
		examples = append(examples, read.examples[0])
	}
	return &ffcli.Command{
		Name:        name,
		ShortUsage:  "asc cloudkit " + name + " <subcommand> [flags]",
		ShortHelp:   shortHelp,
		LongHelp:    shortHelp + "\n\n" + managementTokenHelp + "\n\nExamples:\n  " + strings.Join(examples, "\n  "),
		FlagSet:     fs,
		UsageFunc:   d.DefaultUsageFunc,
		Subcommands: subcommands,
		Exec: func(ctx context.Context, args []string) error {
			return flag.ErrHelp
		},
	}
}

func containerReadCommand(d *shared.Deps, read containerRead) *ffcli.Command {
	path := "cloudkit " + read.group + " " + read.name
	fs := d.NewFlagSet(path, flag.ExitOnError)
	teamID := fs.String("team-id", "", "Apple Developer Program team ID")
	container := fs.String("container", "", "iCloud container identifier (e.g. iCloud.com.example.app)")
	var environment, id *string
	usage := "asc " + path + " --team-id ID --container ID"
	if read.environment {
		environment = fs.String("environment", "", "CloudKit environment: development or production")
		usage += " --environment ENV"
	}
	if read.idFlag != "" {
		id = fs.String(read.idFlag, "", read.idHelp)
		usage += " --" + read.idFlag + " " + strings.ToUpper(read.idFlag)
	}
	output := d.BindOutputFlags(fs)
	jsonHelp := "JSON output is Apple's response body unchanged."
	if read.redact {
		jsonHelp = "JSON output is Apple's response body with every token value replaced by\n" +
			strconv.Quote(cloudkitcore.RedactedValue) + "; asc never prints a token value in any format."
	}
	return &ffcli.Command{
		Name:       read.name,
		ShortUsage: usage + " [flags]",
		ShortHelp:  read.shortHelp,
		LongHelp: read.longHelp + "\n\n" + jsonHelp + "\n\n" + managementTokenHelp +
			"\n\nExamples:\n  " + strings.Join(read.examples, "\n  "),
		FlagSet:   fs,
		UsageFunc: d.DefaultUsageFunc,
		Exec: func(ctx context.Context, args []string) error {
			if err := rejectUnexpectedArgs(d, args); err != nil {
				return err
			}
			format, err := shared.ValidateOutputFormat(*output.Output, *output.Pretty)
			if err != nil {
				return d.UsageError(err.Error())
			}
			cleanTeam := strings.TrimSpace(*teamID)
			if cleanTeam == "" {
				return d.RequiredFlag("--team-id")
			}
			cleanContainer := strings.TrimSpace(*container)
			if cleanContainer == "" {
				return d.RequiredFlag("--container")
			}
			env := ""
			if environment != nil {
				if strings.TrimSpace(*environment) == "" {
					return d.RequiredFlag("--environment")
				}
				if env, err = normalizeEnvironment(*environment); err != nil {
					return d.UsageError(err.Error())
				}
			}
			cleanID := ""
			if id != nil {
				if cleanID = strings.TrimSpace(*id); cleanID == "" {
					return d.RequiredFlag("--" + read.idFlag)
				}
			}
			for _, segment := range [][2]string{{"--team-id", cleanTeam}, {"--container", cleanContainer}, {"--" + read.idFlag, cleanID}} {
				if segment[1] == "." || segment[1] == ".." {
					return d.UsageErrorf("%s must not be \".\" or \"..\"", segment[0])
				}
			}
			client, err := cloudkitcore.NewManagementClient(d.HTTPTransport())
			if err != nil {
				return err
			}
			reqCtx, cancel := d.Timeout(ctx)
			defer cancel()
			raw, err := client.GetContainerResource(reqCtx, cleanTeam, cleanContainer, read.segments(env, cleanID)...)
			if err != nil {
				return err
			}
			if read.redact {
				if raw, err = cloudkitcore.RedactValues(raw); err != nil {
					return err
				}
			}
			render := func(renderTo func(io.Writer, []string, [][]string)) func() error {
				return func() error {
					headers, rows, err := read.tableModel(raw)
					if err != nil {
						return fmt.Errorf("decode CloudKit %s: %w", read.group, err)
					}
					renderTo(d.IO.Out, headers, rows)
					return nil
				}
			}
			return d.PrintOutputWithRenderers(raw, format, *output.Pretty, render(asc.RenderTableTo), render(asc.RenderMarkdownTo))
		},
	}
}

const containerFlags = "--team-id TEAM123 --container iCloud.com.example.app"

func rolesCommand(d *shared.Deps) *ffcli.Command {
	return containerGroupCommand(d, "roles", "Read a container's security roles.",
		containerRead{
			group: "roles", name: "list", environment: true,
			shortHelp: "List a container environment's security roles.",
			longHelp:  "List a container environment's security roles.",
			examples:  []string{"asc cloudkit roles list " + containerFlags + " --environment production"},
			segments:  func(env, _ string) []string { return []string{"environments", env, "roles"} },
			tableModel: func(raw json.RawMessage) ([]string, [][]string, error) {
				var body struct {
					Roles []ckRole `json:"roles"`
				}
				if err := json.Unmarshal(raw, &body); err != nil {
					return nil, nil, err
				}
				rows := make([][]string, 0, len(body.Roles))
				for _, role := range body.Roles {
					rows = append(rows, []string{jsonText(role.ID), role.Name, jsonText(role.Type)})
				}
				return []string{"ID", "Name", "Type"}, rows, nil
			},
		},
		containerRead{
			group: "roles", name: "view", environment: true, idFlag: "id", idHelp: "Security role ID",
			shortHelp: "Get a security role and its record type permissions.",
			longHelp:  "Get a security role and its record type permissions.",
			examples:  []string{"asc cloudkit roles view " + containerFlags + " --environment production --id ROLE_ID"},
			segments:  func(env, id string) []string { return []string{"environments", env, "roles", id} },
			tableModel: func(raw json.RawMessage) ([]string, [][]string, error) {
				var body struct {
					Role struct {
						ckRole
						RecordTypePermissions []struct {
							RecordTypeName string          `json:"recordTypeName"`
							Permissions    json.RawMessage `json:"permissions"`
						} `json:"recordTypePermissions"`
					} `json:"role"`
				}
				if err := json.Unmarshal(raw, &body); err != nil {
					return nil, nil, err
				}
				role := body.Role
				head := []string{jsonText(role.ID), role.Name, jsonText(role.Type)}
				rows := [][]string{}
				for _, permission := range role.RecordTypePermissions {
					rows = append(rows, append(slices.Clone(head), permission.RecordTypeName, jsonText(permission.Permissions)))
				}
				if len(rows) == 0 {
					rows = append(rows, append(head, "", ""))
				}
				return []string{"ID", "Name", "Type", "Record Type", "Permissions"}, rows, nil
			},
		},
	)
}

func recordTypesCommand(d *shared.Deps) *ffcli.Command {
	return containerGroupCommand(d, "record-types", "Read a container's record types and their fields.",
		containerRead{
			group: "record-types", name: "list", environment: true,
			shortHelp: "List a container environment's record types.",
			longHelp:  "List a container environment's record types.",
			examples:  []string{"asc cloudkit record-types list " + containerFlags + " --environment development"},
			segments:  func(env, _ string) []string { return []string{"environments", env, "recordTypes"} },
			tableModel: func(raw json.RawMessage) ([]string, [][]string, error) {
				var body struct {
					RecordTypes []ckRecordType `json:"recordTypes"`
				}
				if err := json.Unmarshal(raw, &body); err != nil {
					return nil, nil, err
				}
				rows := make([][]string, 0, len(body.RecordTypes))
				for _, recordType := range body.RecordTypes {
					rows = append(rows, []string{recordType.RecordTypeName, jsonText(recordType.RecordIDType), strconv.Itoa(len(recordType.Fields))})
				}
				return []string{"Record Type", "Record ID Type", "Fields"}, rows, nil
			},
		},
		containerRead{
			group: "record-types", name: "view", environment: true, idFlag: "name", idHelp: "Record type name",
			shortHelp: "Get a record type and its fields.",
			longHelp:  "Get a record type and its fields, with each field's index flags.",
			examples:  []string{"asc cloudkit record-types view " + containerFlags + " --environment development --name Post"},
			segments:  func(env, name string) []string { return []string{"environments", env, "recordTypes", name} },
			tableModel: func(raw json.RawMessage) ([]string, [][]string, error) {
				var body struct {
					RecordType ckRecordType `json:"recordType"`
				}
				if err := json.Unmarshal(raw, &body); err != nil {
					return nil, nil, err
				}
				rows := make([][]string, 0, len(body.RecordType.Fields))
				for _, field := range body.RecordType.Fields {
					rows = append(rows, []string{
						field.Name, jsonText(field.Type), boolString(field.IsUserCreated),
						boolString(field.IsQueryable), boolString(field.IsSearchable), boolString(field.IsSortable),
					})
				}
				return []string{"Field", "Type", "User Created", "Queryable", "Searchable", "Sortable"}, rows, nil
			},
		},
	)
}

func settingsCommand(d *shared.Deps) *ffcli.Command {
	return containerGroupCommand(d, "settings", "Read a container environment's settings.",
		containerRead{
			group: "settings", name: "view", environment: true,
			shortHelp: "Get a container environment's settings.",
			longHelp:  "Get a container environment's settings, such as its fallback URL.",
			examples:  []string{"asc cloudkit settings view " + containerFlags + " --environment production"},
			segments:  func(env, _ string) []string { return []string{"environments", env, "settings"} },
			tableModel: func(raw json.RawMessage) ([]string, [][]string, error) {
				var body struct {
					Settings struct {
						FallbackURL string `json:"fallbackUrl"`
					} `json:"settings"`
				}
				if err := json.Unmarshal(raw, &body); err != nil {
					return nil, nil, err
				}
				return []string{"Fallback URL"}, [][]string{{body.Settings.FallbackURL}}, nil
			},
		},
	)
}

func membersCommand(d *shared.Deps) *ffcli.Command {
	return containerGroupCommand(d, "members", "Read a container's team members and their CloudKit permissions.",
		containerRead{
			group: "members", name: "list",
			shortHelp: "List a container's team members and their CloudKit permissions.",
			longHelp:  "List a container's team members and their CloudKit permissions.",
			examples:  []string{"asc cloudkit members list " + containerFlags},
			segments:  func(_, _ string) []string { return []string{"teamMembers"} },
			tableModel: func(raw json.RawMessage) ([]string, [][]string, error) {
				var body struct {
					Members []struct {
						FirstName    string          `json:"firstName"`
						LastName     string          `json:"lastName"`
						AppleID      string          `json:"appleId"`
						ProgramAdmin bool            `json:"programAdmin"`
						Permissions  json.RawMessage `json:"permissions"`
					} `json:"members"`
				}
				if err := json.Unmarshal(raw, &body); err != nil {
					return nil, nil, err
				}
				rows := make([][]string, 0, len(body.Members))
				for _, member := range body.Members {
					name := strings.TrimSpace(member.FirstName + " " + member.LastName)
					rows = append(rows, []string{name, member.AppleID, boolString(member.ProgramAdmin), jsonText(member.Permissions)})
				}
				return []string{"Name", "Apple ID", "Program Admin", "Permissions"}, rows, nil
			},
		},
	)
}

func tokensCommand(d *shared.Deps) *ffcli.Command {
	return containerGroupCommand(d, "tokens", "Read a container environment's API tokens and keys without their values.",
		containerRead{
			group: "tokens", name: "list", environment: true, redact: true,
			shortHelp: "List a container environment's API tokens and keys without their values.",
			longHelp: `List the API tokens and server-to-server keys of a container environment,
shown in CloudKit Console under Tokens & Keys.`,
			examples: []string{"asc cloudkit tokens list " + containerFlags + " --environment production"},
			segments: func(env, _ string) []string { return []string{"environments", env, "secrets"} },
			tableModel: func(raw json.RawMessage) ([]string, [][]string, error) {
				var body struct {
					Secrets []struct {
						SecretID json.RawMessage `json:"secretId"`
						Type     json.RawMessage `json:"type"`
						Name     string          `json:"name"`
						Active   bool            `json:"active"`
					} `json:"secrets"`
				}
				if err := json.Unmarshal(raw, &body); err != nil {
					return nil, nil, err
				}
				rows := make([][]string, 0, len(body.Secrets))
				for _, secret := range body.Secrets {
					rows = append(rows, []string{jsonText(secret.SecretID), jsonText(secret.Type), secret.Name, boolString(secret.Active)})
				}
				return []string{"ID", "Type", "Name", "Active"}, rows, nil
			},
		},
	)
}

type ckRole struct {
	ID   json.RawMessage `json:"id"`
	Name string          `json:"name"`
	Type json.RawMessage `json:"type"`
}

type ckRecordType struct {
	RecordTypeName string          `json:"recordTypeName"`
	RecordIDType   json.RawMessage `json:"recordIdType"`
	Fields         []struct {
		Name          string          `json:"name"`
		Type          json.RawMessage `json:"type"`
		IsUserCreated bool            `json:"isUserCreated"`
		IsQueryable   bool            `json:"isQueryable"`
		IsSearchable  bool            `json:"isSearchable"`
		IsSortable    bool            `json:"isSortable"`
	} `json:"fields"`
}

// jsonText renders a member whose JSON type Apple does not document: a string
// as its text, a list of strings joined with commas, anything else as JSON.
func jsonText(raw json.RawMessage) string {
	var text string
	if json.Unmarshal(raw, &text) == nil {
		return text
	}
	var list []string
	if json.Unmarshal(raw, &list) == nil {
		return strings.Join(list, ", ")
	}
	if len(raw) == 0 || string(raw) == "null" {
		return ""
	}
	return string(raw)
}
