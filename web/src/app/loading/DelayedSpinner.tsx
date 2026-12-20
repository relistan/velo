import type { JSX } from "preact";
import type { Clock } from "../clock";
import { useDelayedFlag } from "./useDelayedFlag";
import "./loading.css";

/**
 * DelayedSpinner renders a spinner with a visible label, but only once it has
 * been active for longer than the spinner delay. Until then it renders nothing,
 * so a fast or cached load never flashes one. The label is the accessible name:
 * the container is a polite status region and the ring itself is decorative.
 * Under prefers-reduced-motion the ring stops (base.css) and the label alone
 * carries the message.
 */
export function DelayedSpinner(props: {
  readonly clock: Clock;
  readonly label: string;
  readonly active?: boolean;
  readonly class?: string;
}): JSX.Element | null {
  const { clock, label, active = true, class: extra } = props;
  const shown = useDelayedFlag(clock, active);

  if (!shown) {
    return null;
  }

  return (
    <div class={["spinner", extra ?? ""].filter((part) => part !== "").join(" ")} role="status">
      <span class="spinner__ring" aria-hidden="true" />
      <span class="spinner__label">{label}</span>
    </div>
  );
}
