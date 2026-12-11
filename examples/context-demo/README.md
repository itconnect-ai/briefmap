# Context demo: current decisions vs. old drafts

This demo creates its own synthetic Markdown workspace. It does not need a real vault, an AI account, or an API key. The commands index only the temporary fixture and do not change your notes.

## Try it with two notes

From the repository root, run the commands below with Node/npm. The first run downloads the published binary; no Go or Python is needed for this example. It indexes only the two supplied sample notes.

```bash
npm exec --yes --package=briefmap@0.3.0 -- briefmap search '월말 정산' --dir examples/context-demo/quickstart --where status=active --budget 400
npm exec --yes --package=briefmap@0.3.0 -- briefmap read 'current.md#month-end-close' --dir examples/context-demo/quickstart --max-tokens 180
```

The search should return `current.md` and its 11 a.m. deadline. The second command shows the matching section. The draft (4 p.m.) is in the same directory and should not appear in the filtered search.

## Try the status change

From the repository root, run the command below with the Briefmap executable on PATH. This check needs Python 3, but no `rg`, tokenizer, or model account.

```bash
python3 examples/context-demo/status_transition.py --briefmap briefmap --json status-transition.json
```

The script creates three notes in one temporary folder. After `a.md` changes from active to draft and `b.md` becomes active, the next search selects `b.md` without a manual reindex. Removing its `status` then yields no active matches; removing the search filter makes `b.md` visible again. A status filter applies the labels supplied by the team. It does not determine which note is approved when the label is missing or wrong.

## Reproduce the comparison

From the repository root, with Go compatible with `go.mod`, Python with `tiktoken`, and `rg` on PATH:

```bash
go build -o ./briefmap ./cmd/briefmap
python3 examples/context-demo/run.py --briefmap ./briefmap --layout separate --json demo-separate.json
python3 examples/context-demo/run.py --briefmap ./briefmap --layout mixed --json demo-mixed.json
```

Use an isolated Python environment to install the optional `tiktoken` dependency if needed. Its tokenizer data may require a one-time download. The CLI's default indexing and search don't call a model.

## What is compared?

Each English or Korean query has an active source and a conflicting draft. The separate layout puts the drafts in their own folder; the mixed layout puts them alongside active notes with neutral filenames. The baselines are reading the entire fixture, running `rg -F -i -C 2` across all folders, excluding the dedicated drafts folder, and prefiltering files with the exact active header before running `rg`. The last baseline parses the demo's controlled header in Python; it is not a general YAML parser. Briefmap applies `status=active` and reads the top section with a token budget.

All methods returned the expected evidence on all four queries in both layouts. Folder-filtered `rg` returned no conflicts when drafts were separate but retrieved all four conflicting drafts when they shared the folder. In the mixed layout, the header-aware `rg` baseline and Briefmap both returned zero conflicting drafts: 257 and 726 output tokens, respectively. If you already have suitable metadata filtering, you may not need Briefmap. The example illustrates its built-in status filter and section reads; it does not rank strategies on real workspaces.

The report counts retrieved text with `cl100k_base`, including the displayed search/read headers. The two-step Briefmap comparison used eight search/read commands; each `rg` baseline used four retrieval commands. Setup and indexing are separate. The report does not measure answer accuracy, chat-level input, cache behavior, or API charges. The JSON includes each query's outputs for inspection.
