package rabbitmq

import contracts "pulsewatch-contracts"

const (
	ExchangeName         = contracts.ExchangeName
	DLXExchangeName      = contracts.DLXExchangeName
	EmailQueue           = contracts.EmailQueue
	WebhookQueue         = contracts.WebhookQueue
	DeliveryOutcomeQueue = contracts.DeliveryOutcomeQueue
	ResultsQueue         = contracts.ResultsQueue

	RoutingKeyEmailVerification       = contracts.RoutingKeyEmailVerification
	RoutingKeyEmailPasswordReset      = contracts.RoutingKeyEmailPasswordReset
	RoutingKeyEmailResendVerification = contracts.RoutingKeyEmailResendVerification
	RoutingKeyEmailIncidentOpened     = contracts.RoutingKeyEmailIncidentOpened
	RoutingKeyEmailIncidentResolved   = contracts.RoutingKeyEmailIncidentResolved
	RoutingKeyWebhookDispatch         = contracts.RoutingKeyWebhookDispatch
	RoutingKeyDeliveryOutcome         = contracts.RoutingKeyDeliveryOutcome
	RoutingKeyResult                  = contracts.RoutingKeyResult
)

type (
	BaseEvent                    = contracts.BaseEvent
	VerificationEmailPayload     = contracts.VerificationEmailPayload
	PasswordResetEmailPayload    = contracts.PasswordResetEmailPayload
	IncidentOpenedEmailPayload   = contracts.IncidentOpenedEmailPayload
	IncidentResolvedEmailPayload = contracts.IncidentResolvedEmailPayload
	WebhookDispatchPayload       = contracts.WebhookDispatchPayload
	DeliveryOutcomePayload       = contracts.DeliveryOutcomePayload
	CheckResult                  = contracts.CheckResult
)
