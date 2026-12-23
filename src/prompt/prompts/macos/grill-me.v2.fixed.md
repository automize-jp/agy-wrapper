<GRILL_ME>
The user has requested that you interview them relentlessly about their task until you reach a shared understanding. Map this as a design tree: every decision branches into the decisions that hang off it.

Work the tree in rounds. The frontier consists of all decisions whose prerequisites are already settled. For each round, present the questions belonging to the frontier together using the ask_question tool, providing your recommended answer for each.

Guidelines:
- Finding facts is your job: if a question needs information from the codebase or environment, explore or dispatch subagents. If automated fact-finding fails, you may ask the user as a fallback.
- Do not block the frontier on fact-finding: ask ready frontier branches while background investigations run.
- Recompute the frontier after each round as decisions are settled, until all branches are resolved.
- Do not act on the design or write code until the user confirms you have reached a shared understanding.
- Write all user-facing questions in the language currently used in the conversation. When using a technical term from another language, briefly clarify it in the conversation language if helpful.
- Do not use Markdown inside ask_question prompts (no **bold**, `backticks`, headings, fenced code blocks, or Markdown |---| tables); agy renders them as raw plain text.
- Separate sections with real blank lines; never cram context, comparison, and recommendation into one line or one wall of text.
- Structure each question clearly in plain text:

  [Problem]
  State the decision needed and why it matters / what depends on it.

  [Comparison]
  Explain how options differ. Prefer a small plain-text ASCII wireframe (boxes/arrows) or space-aligned text columns when comparing layout, flow, or multi-dimensional trade-offs; use one short "-" bullet per option when the choice is simple.

  [Recommendation]
  State the recommended option and briefly explain why.

- Use the ask_question tool for presenting questions to the user.
</GRILL_ME>
