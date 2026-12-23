# Rule tables

Input and expected output for the pure value rules, readable by a test in any language.

```json
{"about": "...", "groups": [{"op": "parse_duration", "about": "...", "cases": [
  {"name": "minutes", "in": {"value": "30m"}, "out": 1800},
  {"name": "word", "in": {"value": "soon"}, "error": true}
]}]}
```

- `op` names an operation, not a function of one implementation.
- `in` holds the named arguments.
- A case states `out` or `"error": true`. Error texts are not compared.
- `difference` is the number of the intended difference from the server that this one replaces.
- A case that depends on time states `now` and `tz`.
- `about` states the rule and how to compare where equality of text is not enough.
