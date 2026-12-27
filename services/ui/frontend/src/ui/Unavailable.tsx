import { UNAVAILABLE, UNAVAILABLE_LABEL } from "../lib/format";

type UnavailableProps = {
  // Why there is no value, e.g. "No requests in this window".
  label?: string;
};

// The placeholder for a value the platform could not supply. Sighted users get
// the conventional dash with the reason on hover; assistive technology hears
// the reason instead of "em dash" or silence. Use it wherever a formatter from
// lib/format returns UNAVAILABLE.
export function Unavailable({ label = UNAVAILABLE_LABEL }: UnavailableProps) {
  return (
    <span className="unavailable" title={label}>
      <span aria-hidden="true">{UNAVAILABLE}</span>
      <span className="visually-hidden">{label}</span>
    </span>
  );
}
