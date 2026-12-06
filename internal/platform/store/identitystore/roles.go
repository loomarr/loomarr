package identitystore

import (
	"context"
	"time"

	"github.com/loomarr/loomarr/internal/people/access"
	"github.com/loomarr/loomarr/internal/people/contact"
	"github.com/loomarr/loomarr/internal/people/notifications"
)

// The roles below name the people-domain records (access, contact, notifications) in their
// signatures, so they sit beside the Store that implements them. The aggregate store embeds them
// without importing those domains.

// ContactAddressStore is the contact address surface. Contact addresses are optional and
// independent from usernames/credential paths (§11).
type ContactAddressStore interface {
	GetContactAddresses(ctx context.Context, userID string) (contact.Set, error)
	ListContactAddresses(ctx context.Context) ([]contact.Address, error)
	GetVerifiedContactAddressByNormalized(ctx context.Context, normalized string) (contact.Address, error)
	PutPendingContactAddress(ctx context.Context, address contact.Address) error
	VerifyPendingContactAddress(ctx context.Context, userID, normalized string, at time.Time) (contact.Address, error)
	DeletePendingContactAddress(ctx context.Context, userID string) error
	DeleteContactAddresses(ctx context.Context, userID string) error
}

// NotificationStore owns provider-neutral intents and bounded delivery work (§11).
type NotificationStore interface {
	SaveNotificationDestinationRecord(context.Context, notifications.DestinationRecord) error
	GetNotificationDestinationRecord(context.Context, string) (notifications.DestinationRecord, error)
	ListNotificationDestinationRecords(context.Context) ([]notifications.DestinationRecord, error)
	ListNotificationDestinationHealth(context.Context) (map[string]notifications.DestinationHealth, error)
	DeleteNotificationDestination(context.Context, string) error
	ListNotificationReferenceRecipients(context.Context, notifications.ReferenceKind, string) ([]string, error)
	CreateNotificationIntent(context.Context, notifications.Intent, []notifications.Attempt) (notifications.Intent, bool, error)
	GetNotificationIntent(context.Context, string) (notifications.Intent, error)
	ListNotificationIntentsByReference(context.Context, notifications.ReferenceKind, string) ([]notifications.Intent, error)
	ListNotificationAttempts(context.Context, string) ([]notifications.Attempt, error)
	ClaimDueNotificationAttempt(context.Context, string, time.Time, time.Duration) (notifications.Attempt, error)
	CompleteNotificationAttempt(context.Context, notifications.Completion) error
	PurgeTerminalNotifications(context.Context, time.Time) (int, error)
}

// InvitationStore owns administrator admission decisions and hashed grants (§11).
type InvitationStore interface {
	CreateInvitation(ctx context.Context, value access.Invitation, address *contact.Address) error
	GetInvitation(ctx context.Context, id string, now time.Time) (access.Invitation, error)
	GetInvitationByGrant(ctx context.Context, tokenHash string, now time.Time) (access.Invitation, error)
	ListInvitations(ctx context.Context, now time.Time) ([]access.Invitation, error)
	GetInvitationContactAddress(ctx context.Context, invitationID string) (contact.Address, error)
	ReplaceInvitationGrant(ctx context.Context, invitationID string, grant access.Grant, at time.Time) error
	AddInvitationGrant(ctx context.Context, invitationID string, grant access.Grant, at time.Time) error
	RevokeInvitationGrant(ctx context.Context, tokenHash string, at time.Time) error
	ListInvitationGrants(ctx context.Context, invitationID string) ([]access.Grant, error)
	RevokeInvitation(ctx context.Context, invitationID string, at time.Time) error
	PurgeTerminalInvitations(ctx context.Context, before time.Time) (int, error)
	RedeemInvitation(
		ctx context.Context,
		grantHash string,
		user User,
		session Session,
		at time.Time,
	) (access.Invitation, error)
}

// PasswordRecoveryStore owns local-password recovery lifecycles and hashed grants (§11).
type PasswordRecoveryStore interface {
	CreatePasswordRecovery(context.Context, access.RecoveryRecord) error
	GetPasswordRecovery(context.Context, string, time.Time) (access.RecoveryRecord, error)
	GetPasswordRecoveryByGrant(context.Context, string, time.Time) (access.RecoveryRecord, error)
	AddPasswordRecoveryGrant(context.Context, string, access.RecoveryGrant, time.Time) error
	RevokePasswordRecoveryGrant(context.Context, string, time.Time) error
	ListPasswordRecoveryGrants(context.Context, string) ([]access.RecoveryGrant, error)
	RedeemPasswordRecovery(context.Context, string, string, time.Time) (access.RecoveryRecord, error)
	PurgeTerminalPasswordRecoveries(context.Context, time.Time) (int, error)
}
