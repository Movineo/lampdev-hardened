# Payguard failure modes

This matrix covers implemented simulation and invariant behavior. It does not
claim that Safaricom retries or callback delivery follow every modeled path;
official production behavior remains to be documented.

| Failure mode | Handling | Proof/test |
|---|---|---|
| Duplicate callbacks | Persist each callback fact, mark raw-payload duplicates, append only once to the unique callback-hash state. Callback does not confirm. | `TestDuplicateCallbacksAreRecordedButDoNotChangeOutcome`, `TestSimulatorEmitsDuplicateCallbacksWithoutConfirming`, `TestConcurrentDuplicateCallbacksAreDurablySerialized` |
| Delayed callbacks | Callback remains encrypted in the durable inbox until an asynchronous processor maps its CheckoutRequestID and appends it. | `TestDelayedCallbackRemainsQueuedUntilProcessorRuns`, `TestCallbackIsDurablySanitizedBeforeInboxDeletion` |
| Missing callbacks | Poll via STK Push Query after the configured delay and confirm only on a successful authoritative query or statement match. | `TestMissingCallbackIsRecoveredByVerificationPoll`, `TestPollerUsesDelayAndBackoffForVerification` |
| Out-of-order callbacks | CheckoutRequestID lookup binds callbacks to the correct payment stream; callback order does not determine confirmation. | `TestOutOfOrderCallbacksStayBoundToTheirCheckoutIDs` |
| Spoofed callbacks | Callback receipt and amount are untrusted hints. No callback-only confirmation event is generated; verification or reconciliation is required. | `TestSpoofedCallbackCannotConfirmPayment`, `TestCallbackAloneCannotConfirmPayment` |
| 1037 then later success | 1037 is loaded as `unknown_verify` only in test/unofficial configuration. The poller keeps the payment unknown, then can confirm a later successful query. | `TestResultCode1037FollowedByLaterSuccess`, `Test1037RemainsUnknownAndCanBecomeNeedsReview`, `TestUnverifiedSuccessClassificationFailsClosed` |
| Timeout limbo | Push or query ambiguity becomes unknown and does not auto-fail. After the configured hard window, it becomes `NeedsReview`. | `TestTimeoutLimboBecomesNeedsReviewNotFailure`, `TestPollerMarksUnresolvedPaymentNeedsReviewAtFinalWindow` |
| Callback shuffle/fuzz | Callback sets are processed by a stable stream state; shuffling or duplicating callbacks cannot credit the payment twice. | `FuzzCallbackShuffleAndDuplicationDoesNotChangeBusinessState`, `TestVerifiedPaymentConfirmsAtMostOnceAndReplaysDeterministically` |
| Concurrent callbacks | Repository/ledger locking serializes callback first/duplicate classification and JSONL append. | `TestConcurrentDuplicateCallbacksAreSerialized`, `TestConcurrentDuplicateCallbacksAreDurablySerialized` |
| Replay/tamper | State and history replay must reproduce the same state/hash; modified or missing integrity sidecars fail startup or verification. | `TestVerifiedPaymentConfirmsAtMostOnceAndReplaysDeterministically`, `TestRepositoryPersistsAndRebuildsPaymentStreamsAndIndexes`, `TestRepositoryRejectsTamperedEventHistory` |

## Recovery invariant

The callback inbox may contain a raw payload before processing. The payment
stream may contain only a hash and minimum parsed fields. The inbox record is
deleted only after the sanitized callback event and history sidecar are
durable. Startup recreates lookup indexes from payment event streams; indexes
are never independently authoritative.
