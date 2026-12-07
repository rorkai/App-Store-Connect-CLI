package certificates

import (
	"context"

	"github.com/peterbourgon/ff/v3/ffcli"

	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/asc"
	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/cli/shared"
)

// newCertificatesRelationshipsCommand returns the links command group.
func newCertificatesRelationshipsCommand(d *shared.Deps) *ffcli.Command {
	return shared.NewGroupCommand(d, shared.GroupHelp{
		Name:       "links",
		ShortUsage: "asc certificates links <subcommand> [flags]",
		ShortHelp:  "View certificate relationship linkages.",
		LongHelp: `View certificate relationship linkages.

Examples:
  asc certificates links pass-type-id --id "CERT_ID"`,
	},
		newCertificatesRelationshipsPassTypeIDCommand(d),
	)
}

// newCertificatesRelationshipsPassTypeIDCommand returns the pass-type-id links command.
func newCertificatesRelationshipsPassTypeIDCommand(d *shared.Deps) *ffcli.Command {
	return shared.BuildIDGetCommand(shared.IDGetCommandConfig{
		Name:       "pass-type-id",
		ShortUsage: "asc certificates links pass-type-id --id \"CERT_ID\"",
		ShortHelp:  "Get pass type ID relationship for a certificate.",
		LongHelp: `Get pass type ID relationship for a certificate.

Examples:
  asc certificates links pass-type-id --id "CERT_ID"`,
		IDUsage:            "Certificate ID",
		IDType:             "certificates",
		RequiredDiagnostic: true,
		Fetch: func(ctx context.Context, client *asc.Client, id string) (any, error) {
			return client.GetCertificatePassTypeIDRelationship(ctx, id)
		},
		Deps: d,
	})
}
