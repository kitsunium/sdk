package plug

import "context"

// The mail subsystem's spool and transport (ADR 0179 §3, step 6), which
// framework/internal/app/mailengine implements over the SDK's mail spool and
// its transports.

// MailSpool is one mailer's outbox as the framework's core uses it: a mail put in it
// at once or under an ID the framework minted, the loop that hands each mail to the
// transport, and its dead letters.
type MailSpool interface {
	// Send puts msg in the outbox — in the transaction ctx carries for its
	// database, when it lives on one — and returns its outbox ID.
	Send(ctx context.Context, msg MailValue) (string, error)
	// SendWithID puts msg in the outbox under id, minted by the framework.
	SendWithID(ctx context.Context, id string, msg MailValue) error
	// DeadLetters returns up to maxLetters of the mails earlier runs gave up
	// on, oldest first, each with why.
	DeadLetters(ctx context.Context, maxLetters int) ([]MailDeadLetterValue, error)
	// Run hands each mail to the transport until ctx ends.
	Run(ctx context.Context) error
	// Close releases the outbox.
	Close() error
}

// MailSender is what a mailer hands a mail to: the SDK's SMTP transport,
// or its capture transport, which delivers nothing. It grows by the sibling
// below.
type MailSender interface {
	// Send delivers msg.
	Send(ctx context.Context, msg MailValue) error
}

// MailCaptureSource is a transport that keeps what it composed: the capture
// transport, whose last message the Studio's mailbox shows. A sibling of
// [MailSender].
type MailCaptureSource interface {
	// Composed is the last message the transport composed, nil for none.
	Composed() []byte
}
