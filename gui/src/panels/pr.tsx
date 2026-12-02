// The automatic tag of an instance's pull requests: a badge for each, with a
// person for its review, coloured by it.
import { GitPullRequest, User, UserCheck, UserX } from "lucide-react";
import { openPr } from "../actions/instances";
import type { PrRef } from "../api/proto.gen";
import { Badge, cx } from "../ui/basic";
import type { PrBadge, PrReview, Ref, Tone } from "../lib/instance";

/** The person of a review: ticked when approved, crossed when changes are
 * asked for, plain while waiting. */
export function ReviewIcon({ review, size = 12 }: { review: PrReview; size?: number }) {
  const Person = review.state === "approved" ? UserCheck : review.state === "changes" ? UserX : User;
  return <Person size={size} className={cx("pr-tone", `tone-${review.tone}`)} aria-label={review.word} />;
}

const WORST: Tone[] = ["danger", "warning", "neutral", "success", "merged"];

/** The badges, each opening its PR. With checks, each shows its checks. Past
 * max, the first stand for themselves and one more for the rest. */
export function PrBadges({ r, badges, prs, checks, max = Infinity }: { r: Ref; badges: PrBadge[]; prs: PrRef[]; checks?: boolean; max?: number }) {
  const shown = badges.length > max ? badges.slice(0, Math.max(1, max - 1)) : badges;
  const rest = badges.slice(shown.length);
  const tone = WORST.find((t) => rest.some((b) => b.tone === t)) ?? "neutral";
  return (
    <>
      {shown.map((b, i) => (
        <span key={b.ref?.url ?? i} className="pr-chip">
          <Badge tone={b.tone} title={b.ref ? `#${b.ref.number} ${b.ref.title}` : "Open the pull request"} tip={<PrTip b={b} prs={prs} />} onClick={() => void openPr(r, b.ref)}>
            <GitPullRequest size={11} /> {b.label}
            {b.review && <ReviewIcon review={b.review} size={11} />}
          </Badge>
          {checks && b.checks && <Badge tone={b.checks.tone} title="Checks that passed">{`Checks ${b.checks.label}`}</Badge>}
        </span>
      ))}
      {rest.length > 0 && (
        <Badge tone={tone} title={`${rest.length} more pull requests`} tip={<div className="pr-tip">{rest.map((b) => <PrTip key={b.ref?.url} b={b} prs={prs} />)}</div>} onClick={() => void openPr(r)}>
          +{rest.length}
        </Badge>
      )}
    </>
  );
}

function PrTip({ b, prs }: { b: PrBadge; prs: PrRef[] }) {
  return (
    <div className="pr-tip">
      {b.ref ? <PrTitle p={b.ref} /> : prs.map((p) => <PrTitle key={p.url} p={p} />)}
      {b.review && (
        <span className="row">
          <ReviewIcon review={b.review} /> {b.review.word}
        </span>
      )}
      {b.checks && <span className={cx("pr-tone", `tone-${b.checks.tone}`)}>Checks {b.checks.label} passed</span>}
    </div>
  );
}

export function PrTitle({ p }: { p: PrRef }) {
  return (
    <span>
      <span className="faint">#{p.number}</span> {p.title}
      {p.state === "PR_STATE_MERGED" ? <span className="faint"> · merged</span> : p.state === "PR_STATE_CLOSED" ? <span className="faint"> · closed</span> : null}
    </span>
  );
}
