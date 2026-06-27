# book-info

A command-line tool for extracting metadata and chapter word counts from EPUB files.

Written by [DeepSeek](https://deepseek.ai) and [OpenCode](https://opencode.ai).

## Installation

Requires Go 1.22 or later.

```bash
git clone https://github.com/enlarsen/book-info.git
cd book-info
go build -o book-info .
```

## Usage

```
book-info [flags] <epub-file|directory> ...
```

### Flags

| Flag | Description |
|------|-------------|
| `-r`, `-R` | Recursively search subdirectories for `.epub` files |
| `-md`, `--md` | Output in Markdown format |

### Examples

```bash
# Single file
book-info mybook.epub

# All EPUBs in a directory
book-info ./books/

# Recursive search with markdown output
book-info -r -md ./library/
```

### Output

Displays:
- **Metadata** — title, creator, language, identifier, publisher, rights, description, word count, and all other Dublin Core metadata fields
- **Chapters** — chapter titles with word counts
```

