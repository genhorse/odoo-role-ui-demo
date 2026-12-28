// Server-side business rules, versioned by invoice effective date.
// Edit this file and run git pull in prod; no Go rebuild or Odoo restart needed.

const RULES_BY_DATE = [
  {
    from: "2027-01-01",
    label: "2027 rules",
    dailyPenaltyRate: 0.008, // Example: updated daily rate from Jan 1, 2027
    maxPenaltyRate: 0.20,
    graceDays: 3             // 3-day grace period before penalty starts
  },
  {
    from: "2026-01-01",
    label: "2026 rules",
    dailyPenaltyRate: 0.005, // 0.5% per overdue day
    maxPenaltyRate: 0.15,
    graceDays: 0
  }
];

function pickRule(invoiceDate) {
  const d = invoiceDate || "2026-01-01";
  for (let i = 0; i < RULES_BY_DATE.length; i++) {
    if (d >= RULES_BY_DATE[i].from) {
      return RULES_BY_DATE[i];
    }
  }
  return RULES_BY_DATE[RULES_BY_DATE.length - 1];
}

function calcPenalty(inv) {
  const rule = pickRule(inv.date);
  const rawLate = inv.days_late || 0;
  const effectiveLate = Math.max(0, rawLate - rule.graceDays);

  let penalty = 0;
  if (effectiveLate > 0 && inv.amount_due > 0) {
    const rate = Math.min(effectiveLate * rule.dailyPenaltyRate, rule.maxPenaltyRate);
    penalty = Math.round(inv.amount_due * rate * 100) / 100;
  }

  return {
    penalty: penalty,
    total_with_penalty: Math.round((inv.amount_due + penalty) * 100) / 100,
    rule_label: rule.label
  };
}

function matchBankLine(lineAmount, invoiceDue) {
  const diff = Math.round((lineAmount - invoiceDue) * 100) / 100;
  const absDiff = Math.abs(diff);

  if (absDiff <= 0.01) {
    return { status: "exact", diff: 0 };
  }
  if (invoiceDue > 0 && absDiff / invoiceDue <= 0.02) {
    return { status: "tolerance", diff: diff };
  }
  return { status: "partial", diff: diff };
}