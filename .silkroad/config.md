---
# Project Silkroad config for Velo.
# Agent profiles merge per key (a same-named profile replaces the global one
# wholesale), so only set what differs here. The global config defines codex,
# claude, and fake; do not redefine them.
#
# Stage agents run on Caravan with GLM-5.3 (the pipeline sets
# agent="caravan", model="architect/glm-5.3"). The supervisor runs on Codex with
# DeepSeek (the pipeline sets supervisor.agent/supervisor.model).
default_agent: caravan

agents:
  caravan:
    kind: acp
    # Caravan serves ACP on stdio with no arguments. The flags make it read the
    # same Architect profile Codex uses, so both agents share one provider and
    # one credential (ARCHITECT_API_KEY in the environment).
    command:
      - /Users/kmatthias/dev/caravan/bin/caravan
      - acp
      - --codex-home
      - /Users/kmatthias/.codex-profiles/architect
    # Caravan advertises config option ids "model" (category model) and
    # "reasoning_effort" (category thought_level). The architect provider only
    # offers "off" effort, so the pipeline never sets reasoning_effort.
    options:
      model: model
      reasoning_effort: reasoning_effort
    # Running in autonomous mode: never blocks on a permission prompt.
    enforces_permissions: false
---

# Project-wide supervisor rules go here (plain Markdown).
# Pipeline-specific rules belong in implement-velo.config.md, beside the graph.
