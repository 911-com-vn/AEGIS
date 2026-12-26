import { Link } from 'react-router-dom';
import { Badge } from '~/components/ui/badge';
import { extractSecurityWarning } from '~/lib/security_warning';
import { t, type Locale } from '~/i18n/messages';
import type { Approval } from '~/api/types';

export interface PermissionOption {
  optionId?: string;
  name?: string;
  label?: string;
  kind?: string;
}

function asNonEmptyString(v: unknown): string | null {
  return typeof v === 'string' && v.trim().length > 0 ? v.trim() : null;
}

function formatJSON(v: unknown) {
  try {
    return JSON.stringify(v, null, 2);
  } catch {
    return String(v);
  }
}

export function extractPermissionOptions(payload: Record<string, unknown>): PermissionOption[] {
  const raw = (payload as { options?: unknown }).options;
  return Array.isArray(raw) ? (raw as PermissionOption[]) : [];
}

export function ApprovalPayloadCard({
  approval,
  locale,
  selectedOptionId,
  onSelectOption,
  showRawByDefault = false,
}: {
  approval: Approval;
  locale: Locale;
  selectedOptionId?: string;
  onSelectOption?: (optionId: string) => void;
  showRawByDefault?: boolean;
}) {
  const payload = approval.payload ?? {};
  const isGate = approval.action === 'factory.gate';
  const isImprovement = approval.action === 'factory.improvement';
  const isAcpPermission = approval.action.startsWith('acp.permission:');

  const options = extractPermissionOptions(payload);
  const securityWarning = extractSecurityWarning(options);
  const chosenOptionId = selectedOptionId || options[0]?.optionId || '';
  const isPending = approval.state === 'pending';

  const gateName = asNonEmptyString(payload.gate);
  const stageName = asNonEmptyString(payload.stage);
  const gatePrompt = asNonEmptyString(payload.prompt);
  const workItemId = asNonEmptyString(payload.work_item_id);

  const proposalId = asNonEmptyString(payload.proposal_id);
  const factoryId = asNonEmptyString(payload.factory_id);
  const target = asNonEmptyString(payload.target);
  const reviewerType = asNonEmptyString(payload.reviewer_type);

  const toolName =
    asNonEmptyString(payload.tool) ??
    asNonEmptyString(payload.tool_name) ??
    (isAcpPermission ? approval.action.replace(/^acp\.permission:/, '') : null);
  const command = asNonEmptyString(payload.command) ?? asNonEmptyString(payload.cmd);
  const cwd = asNonEmptyString(payload.cwd);
  const summary = asNonEmptyString(payload.summary) ?? asNonEmptyString(payload.reason);

  return (
    <div className="space-y-1.5">
      {isGate || gatePrompt ? (
        <div className="rounded border border-border bg-muted/30 p-2 text-xs space-y-1">
          <div className="font-medium">
            {gateName ? `Gate: ${gateName}` : 'Gate request'}
            {stageName ? ` (${stageName})` : ''}
          </div>
          {gatePrompt ? <div className="whitespace-pre-wrap">{gatePrompt}</div> : null}
          <div className="flex flex-wrap gap-2 text-[11px] text-muted-foreground">
            {workItemId ? (
              <span>
                {t(locale, 'approvals.label.work_item')}:{' '}
                {factoryId ? (
                  <Link className="underline hover:text-foreground" to={`/admin/factories/${encodeURIComponent(factoryId)}`}>
                    <code>{workItemId}</code>
                  </Link>
                ) : (
                  <Link className="underline hover:text-foreground" to="/admin/factories">
                    <code>{workItemId}</code>
                  </Link>
                )}
              </span>
            ) : null}
          </div>
        </div>
      ) : null}

      {isImprovement ? (
        <div className="rounded border border-border bg-muted/30 p-2 text-xs space-y-1">
          <div className="flex flex-wrap items-center gap-1.5 font-medium">
            <Badge variant="outline">factory.improvement</Badge>
            {proposalId ? (
              <span>
                {t(locale, 'approvals.label.proposal')}: <code>{proposalId}</code>
              </span>
            ) : null}
          </div>
          <div className="grid grid-cols-1 gap-0.5 text-[11px] text-muted-foreground">
            {factoryId ? (
              <div>
                {t(locale, 'approvals.label.factory')}:{' '}
                <Link
                  className="underline text-foreground"
                  to={`/admin/factories/${encodeURIComponent(factoryId)}/improvements`}
                >
                  <code>{factoryId}</code>
                </Link>
              </div>
            ) : null}
            {target ? (
              <div>
                {t(locale, 'approvals.label.target')}: <code>{target}</code>
              </div>
            ) : null}
            {reviewerType ? (
              <div>
                {t(locale, 'approvals.label.reviewer')}: <span>{reviewerType}</span>
              </div>
            ) : null}
          </div>
        </div>
      ) : null}

      {isAcpPermission || command || toolName ? (
        <div className="rounded border border-border bg-muted/30 p-2 text-xs space-y-1">
          <div className="flex flex-wrap items-center gap-1.5 font-medium">
            <Badge variant="outline">{toolName || 'tool'}</Badge>
            {cwd ? <span className="text-[11px] text-muted-foreground font-mono">{cwd}</span> : null}
          </div>
          {command ? (
            <pre className="rounded bg-background/80 p-1.5 font-mono text-[11px] whitespace-pre-wrap break-all border border-border/60">
              {command}
            </pre>
          ) : null}
          {summary && !gatePrompt ? <div className="text-muted-foreground">{summary}</div> : null}
        </div>
      ) : null}

      {!isGate && !gatePrompt && !isImprovement && !isAcpPermission && !command && !toolName && summary ? (
        <div className="rounded border border-border bg-muted/30 p-2 text-xs">{summary}</div>
      ) : null}

      {securityWarning ? (
        <div className="rounded border border-destructive/40 bg-destructive/10 px-2 py-1 text-[11px] text-destructive">
          {securityWarning}
        </div>
      ) : null}

      {options.length > 0 && isPending && onSelectOption ? (
        <select
          aria-label={`Permission option for ${approval.id}`}
          className="mt-1 rounded border border-border bg-background px-2 py-1 text-xs"
          value={chosenOptionId}
          onChange={(e) => onSelectOption(e.target.value)}
        >
          {options.map((opt, idx) => (
            <option key={opt.optionId || idx} value={opt.optionId || ''}>
              {opt.name || opt.label || opt.optionId || `Option ${idx + 1}`}
            </option>
          ))}
        </select>
      ) : null}

      <details className="text-xs" open={showRawByDefault}>
        <summary className="cursor-pointer text-muted-foreground hover:text-foreground">
          {t(locale, 'approvals.label.raw_payload')}
        </summary>
        <pre className="mt-1 text-[11px] block break-all whitespace-pre-wrap rounded bg-muted/40 p-1.5 font-mono">
          {formatJSON(payload)}
        </pre>
      </details>
    </div>
  );
}
