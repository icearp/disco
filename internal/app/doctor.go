package app

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"slices"

	"github.com/icearp/disco/plugin"
)

// ErrNothingToCheck is the error for an identity that sees no Sub Account.
var ErrNothingToCheck = errors.New("the identity sees no Sub Account whose permissions could be checked")

// The answers about a permission that is not held for sure.
const (
	// PermissionMissing is that of a permission that the identity does not have.
	PermissionMissing = "Missing"
	// PermissionUnknown is that of one that the provider gave no clear answer for.
	PermissionUnknown = "Unknown"
)

// PermissionRow is a permission of a scan that an identity does not have, or that could not
// be checked.
type PermissionRow struct {
	SubAccountId string
	Permission   string

	// Answer is PermissionMissing or PermissionUnknown.
	Answer string

	// Reason says why the answer is not known.
	Reason *string
}

// Permissions is what a provider says about the permissions of an identity.
type Permissions struct {
	PrincipalId string

	// NotHeld are the permissions that are missing or not known, by Sub Account. In a Sub
	// Account that is not in NotAsked, the provider says that the identity has every other
	// permission of a scan.
	NotHeld []PermissionRow

	// NotAsked are the Sub Accounts in which the plugin cannot ask, so that nothing is known
	// of the permissions there.
	NotAsked []string

	// Limits says what the provider's answer leaves out.
	Limits []string
}

// Count returns how many permissions have the answer.
func (p Permissions) Count(answer string) int {
	count := 0
	for _, row := range p.NotHeld {
		if row.Answer == answer {
			count++
		}
	}
	return count
}

// CheckPermissions signs in with the plugin's options and asks which permissions of a scan
// the identity lacks in each Sub Account that it sees.
func (p *Plugin) CheckPermissions(ctx context.Context, options map[string]string) (checked Permissions, err error) {
	descriptor := p.Provider.Descriptor()
	session, err := p.Provider.Open(ctx, options)
	if err != nil {
		return Permissions{}, fmt.Errorf("open a session of %s: %w", descriptor.ServiceProviderName, err)
	}
	defer func() { err = errors.Join(err, closeSession(session, descriptor)) }()
	checked.PrincipalId = session.Identity().PrincipalId
	subAccounts, err := everySubAccount(ctx, session)
	if err != nil {
		return Permissions{}, err
	}
	for _, subAccount := range subAccounts {
		answer, err := session.CheckPermissions(ctx, subAccount)
		if errors.Is(err, plugin.ErrUnsupported) {
			checked.NotAsked = append(checked.NotAsked, subAccount.SubAccountId)
			continue
		}
		if err != nil {
			return Permissions{}, fmt.Errorf("check the permissions in the Sub Account %s: %w", subAccount.SubAccountId, err)
		}
		checked.NotHeld = append(checked.NotHeld, notHeld(subAccount.SubAccountId, answer)...)
		for _, limit := range answer.Limits {
			if !slices.Contains(checked.Limits, limit) {
				checked.Limits = append(checked.Limits, limit)
			}
		}
	}
	return checked, nil
}

func everySubAccount(ctx context.Context, session plugin.Session) ([]plugin.SubAccount, error) {
	partitions, err := session.Partitions(ctx)
	if err != nil {
		return nil, fmt.Errorf("list the partitions: %w", err)
	}
	var all []plugin.SubAccount
	for _, partition := range partitions {
		subAccounts, err := session.SubAccounts(ctx, partition)
		if err != nil {
			return nil, fmt.Errorf("list the Sub Accounts of the partition %s: %w", partition.PartitionId, err)
		}
		all = append(all, subAccounts...)
	}
	if len(all) == 0 {
		return nil, ErrNothingToCheck
	}
	return all, nil
}

// notHeld returns the rows of a Sub Account, the missing permissions first.
func notHeld(subAccountId string, answer plugin.PermissionCheck) []PermissionRow {
	var rows []PermissionRow
	for _, permission := range slices.Sorted(slices.Values(answer.Missing)) {
		rows = append(rows, PermissionRow{SubAccountId: subAccountId, Permission: permission, Answer: PermissionMissing})
	}
	for _, permission := range slices.Sorted(maps.Keys(answer.Unknown)) {
		rows = append(rows, PermissionRow{SubAccountId: subAccountId, Permission: permission, Answer: PermissionUnknown, Reason: orNil(answer.Unknown[permission])})
	}
	return rows
}

// BuildCheck returns the command that checks where the plugin's executable was built, ready
// to run in a shell. It is empty where disco does not know the plugin's repository.
func (i Installed) BuildCheck() string {
	if i.Source == "" {
		return ""
	}
	return "gh attestation verify " + shellWord(i.Executable) + " --repo " + shellWord(i.Source)
}
