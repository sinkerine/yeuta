# Yeuta development

- Enter the pinned shell with `nix develop`. Put databases, generated libraries,
  downloads, caches, and spike outputs under
  `${XDG_CACHE_HOME:-$HOME/.cache}/dev-scratch/yeuta/<workspace>/`.
- Run `nix develop -c just check` before handoff. If only Git LFS pointers are
  present, run `nix develop -c just fixtures` first. `just check quick` reports
  the fixture-dependent checks as not run when objects are missing; it is not
  a substitute for the full check.
- Use only public fixtures listed in `tests/fixtures/manifest.json` or generated
  files in temporary folders. Never use the owner's photos in tests, benchmarks,
  spikes, or calibration (FR-077).
- Keep private paths, host names, and other private values out of the repository.
  For the optional private-value scan, copy `private.example.toml` outside the
  repository and use the default config location or set `YEUTA_PRIVATE`.
- Run E2E journeys only at the end of each phase and at final acceptance, with
  one test worker. Run performance and GPU checks separately.

```qex-e2e yeuta-fullstack
{
  "resources": { "cpu": 4, "mem": "8GiB" },
  "timeout": "60m"
}
```
