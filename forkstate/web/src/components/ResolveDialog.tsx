import { useEffect, useRef, useState, type FormEvent } from "react";
import type {
  PayguardApi,
  ResolvePaymentRequest,
} from "../api";

interface EvidenceOption {
  value: string;
  label: string;
}

export function ResolveDialog({
  api,
  open,
  evidenceOptions,
  onClose,
  onResolve,
}: {
  api: PayguardApi;
  open: boolean;
  evidenceOptions: EvidenceOption[];
  onClose: () => void;
  onResolve: (resolution: ResolvePaymentRequest) => Promise<void>;
}) {
  const dialogRef = useRef<HTMLDialogElement>(null);
  const [actor, setActor] = useState("");
  const [actorError, setActorError] = useState("");
  const [decision, setDecision] = useState<ResolvePaymentRequest["decision"]>("needs_review");
  const [reason, setReason] = useState("");
  const [evidenceRef, setEvidenceRef] = useState("");
  const [confirming, setConfirming] = useState(false);
  const [submitting, setSubmitting] = useState(false);
  const [submitError, setSubmitError] = useState("");

  useEffect(() => {
    const dialog = dialogRef.current;
    if (open && dialog && !dialog.open) dialog.showModal();
    if (!open && dialog?.open) dialog.close();
  }, [open]);

  useEffect(() => {
    if (!open) return;
    let active = true;
    void api.getSession().then(
      (session) => {
        if (active) setActor(session.principal);
      },
      (error: unknown) => {
        if (active) {
          setActorError(
            error instanceof Error
              ? error.message
              : "The authenticated operator could not be loaded.",
          );
        }
      },
    );
    return () => {
      active = false;
    };
  }, [api, open]);

  const canConfirm = decision !== "confirm" || evidenceOptions.length > 0;

  function prepareConfirmation(event: FormEvent<HTMLFormElement>) {
    event.preventDefault();
    setSubmitError("");
    if (!reason.trim() || !actor || !canConfirm) return;
    setConfirming(true);
  }

  async function appendResolution() {
    setSubmitting(true);
    setSubmitError("");
    try {
      await onResolve({
        decision,
        reason: reason.trim(),
        ...(decision === "confirm" ? { evidence_ref: evidenceRef } : {}),
      });
    } catch (error) {
      setSubmitError(
        error instanceof Error
          ? error.message
          : "The resolution could not be appended.",
      );
    } finally {
      setSubmitting(false);
    }
  }

  return (
    <dialog
      aria-labelledby="resolve-dialog-title"
      className="resolve-dialog"
      onCancel={(event) => {
        event.preventDefault();
        onClose();
      }}
      onClose={onClose}
      ref={dialogRef}
    >
      <div className="resolve-dialog-heading">
        <div>
          <span className="eyebrow">APPEND-ONLY ACTION</span>
          <h2 id="resolve-dialog-title">Resolve payment</h2>
        </div>
        <button
          aria-label="Close resolve dialog"
          className="icon-button"
          onClick={onClose}
          type="button"
        >
          <span aria-hidden="true">×</span>
        </button>
      </div>

      {!confirming ? (
        <form className="resolve-form" onSubmit={prepareConfirmation}>
          <label htmlFor="resolve-outcome">Outcome</label>
          <select
            id="resolve-outcome"
            onChange={(event) => {
              const next = event.target.value;
              if (next === "confirm" || next === "fail" || next === "needs_review") {
                setDecision(next);
                setEvidenceRef("");
              }
            }}
            value={decision}
          >
            <option value="confirm">Confirm from existing evidence</option>
            <option value="fail">Mark failed</option>
            <option value="needs_review">Keep in needs review</option>
          </select>

          {decision === "confirm" && (
            <>
              <label htmlFor="resolve-evidence">Verification or statement evidence</label>
              <select
                id="resolve-evidence"
                onChange={(event) => setEvidenceRef(event.target.value)}
                required
                value={evidenceRef}
              >
                <option value="">Choose existing evidence</option>
                {evidenceOptions.map((option) => (
                  <option key={option.value} value={option.value}>{option.label}</option>
                ))}
              </select>
              {evidenceOptions.length === 0 && (
                <p className="field-note">
                  Confirmation is unavailable because no successful query or matched statement evidence is in this timeline.
                </p>
              )}
            </>
          )}

          <label htmlFor="resolve-reason">Reason <span className="required-mark">required</span></label>
          <textarea
            autoFocus
            id="resolve-reason"
            onChange={(event) => setReason(event.target.value)}
            required
            rows={3}
            value={reason}
          />
          <div className="actor-summary">
            <span>Authenticated actor</span>
            <strong>{actor || (actorError ? "Unavailable" : "Loading…")}</strong>
          </div>
          {actorError && <p className="field-error" role="alert">{actorError}</p>}
          {!actor && <p className="field-note">The actor is resolved by the server; enter no actor name here.</p>}
          {!canConfirm && decision === "confirm" && (
            <p className="field-error" role="alert">A successful verification or matched statement line is required.</p>
          )}
          <div className="dialog-actions">
            <button className="button button-secondary" onClick={onClose} type="button">Cancel</button>
            <button
              className="button button-primary"
              disabled={!actor || !canConfirm || !reason.trim()}
              type="submit"
            >
              Review resolution
            </button>
          </div>
        </form>
      ) : (
        <section aria-live="polite" className="resolve-confirmation">
          <h3>Confirm append-only resolution</h3>
          <p>
            This action appends a <strong>ManualResolution</strong> event. It does not delete or edit payment history.
          </p>
          <dl className="resolution-preview">
            <div><dt>Outcome</dt><dd>{decision.replaceAll("_", " ")}</dd></div>
            <div><dt>Actor</dt><dd>{actor}</dd></div>
            <div><dt>Reason</dt><dd>{reason.trim()}</dd></div>
            {decision === "confirm" && (
              <div><dt>Evidence reference</dt><dd className="monospace">{evidenceRef}</dd></div>
            )}
          </dl>
          <p className="field-note">
            {decision === "confirm"
              ? "The service will append PaymentConfirmed after validating the selected evidence."
              : decision === "fail"
                ? "The service will append PaymentFailed after the manual resolution."
                : "The payment will remain available in Needs review."}
          </p>
          {submitError && <p className="field-error" role="alert">{submitError}</p>}
          <div className="dialog-actions">
            <button
              className="button button-secondary"
              disabled={submitting}
              onClick={() => setConfirming(false)}
              type="button"
            >
              Back
            </button>
            <button
              className="button button-primary"
              disabled={submitting}
              onClick={() => void appendResolution()}
              type="button"
            >
              {submitting ? "Appending…" : "Append resolution"}
            </button>
          </div>
        </section>
      )}
    </dialog>
  );
}
