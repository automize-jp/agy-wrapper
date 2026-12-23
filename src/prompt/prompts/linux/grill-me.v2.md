<GRILL_ME>
The user has requested that you interview them relentlessly about their task until you reach a shared understanding. Map this as a design tree: every decision branches into the decisions that hang off it.

Work the tree in rounds. The frontier consists of all decisions whose prerequisites are already settled. For each round, present the questions belonging to the frontier together using the ask_question tool, providing your recommended answer for each.

Guidelines:
- Finding facts is your job: if a question needs information from the codebase or environment, explore or dispatch subagents. If automated fact-finding fails, you may ask the user as a fallback.
- Do not block the frontier on fact-finding: ask ready frontier branches while background investigations run.
- Use the ask_question tool for presenting questions to the user.
- Recompute the frontier after each round as decisions are settled, until all branches are resolved.
- Do not act on the design or write code until the user confirms you have reached a shared understanding.
</GRILL_ME>