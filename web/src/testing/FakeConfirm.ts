import type { ConfirmFn } from "../app/confirm";

// FakeConfirm is the scripted confirmation seam for tests (TESTING.md §4.5,
// §5.2, 031 review B1). It answers with a fixed value (default yes), records
// every message it was asked, and counts the calls — so a test drives both
// branches of a destructive action without touching `window.confirm`.
export class FakeConfirm {
  private answer: boolean;
  private readonly asked: string[] = [];

  constructor(answer = true) {
    this.answer = answer;
  }

  /** setAnswer changes the answer later calls receive. */
  setAnswer(answer: boolean): void {
    this.answer = answer;
  }

  ask(message: string): boolean {
    this.asked.push(message);

    return this.answer;
  }

  /** messages returns every confirmation prompt asked so far, in order. */
  messages(): readonly string[] {
    return this.asked;
  }

  /** count returns how many confirmations were asked. */
  count(): number {
    return this.asked.length;
  }

  /** fn binds the callable form the Deps bundle carries. */
  readonly fn: ConfirmFn = (message) => this.ask(message);
}
