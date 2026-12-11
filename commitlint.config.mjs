export default {
  extends: ["@commitlint/config-conventional"],
  defaultIgnores: false,
  rules: {
    "scope-empty": [2, "never"],
    "scope-case": [2, "always", { cases: ["lower-case"], delimiters: ["/"] }],
    "scope-delimiter-style": [2, "always", ["/"]],
    "subject-case": [0],
    "header-max-length": [0],
    "body-max-line-length": [0],
    "footer-max-line-length": [0],
    "subject-full-stop": [0],
  },
};
