package shipment

import (
	"encoding/json"
	"fmt"
	"regexp"
	"sort"
	"strconv"
	"strings"
)

// DecodeMarkdown reads the same fields as JSON:
//
//	# any title
//	- service: parcel
//	## Sender / ## Recipient
//	- first_name: Anna
//	- address:        (its lines indented below)
//	## Items          (a table whose header row holds the field names)
//	## Notes          (ignored)
//
// It is converted to JSON and decoded strictly, so both formats share one schema.
func DecodeMarkdown(text string, s *Shipment) error {
	root := map[string]any{}
	section := root
	inItems, inNotes := false, false
	var header []string
	items := []any{}
	block := "" // a field whose value goes on in the indented lines below it

	for i, raw := range strings.Split(strings.ReplaceAll(text, "\r\n", "\n"), "\n") {
		line, at := strings.TrimSpace(raw), fmt.Sprintf("line %d: ", i+1)
		if block != "" {
			if line != "" && (raw[0] == ' ' || raw[0] == '\t') && !strings.HasPrefix(line, "- ") {
				section[block] = strings.TrimPrefix(section[block].(string)+"\n"+line, "\n")
				continue
			}
			block = ""
		}
		switch {
		case line == "":
		case strings.HasPrefix(line, "## "):
			name := strings.ToLower(strings.TrimSpace(line[3:]))
			inItems, inNotes = name == "items", name == "notes"
			switch name {
			case "sender", "recipient":
				if _, dup := root[name]; dup {
					return fmt.Errorf("%ssection %q appears twice", at, name)
				}
				section = map[string]any{}
				root[name] = section
			case "items":
				if header != nil {
					return fmt.Errorf("%ssection \"items\" appears twice", at)
				}
			case "notes":
			default:
				return fmt.Errorf("%sunknown section %q (use Sender, Recipient, Items or Notes)", at, name)
			}
		case inNotes || strings.HasPrefix(line, "# "):
		case inItems:
			if !strings.HasPrefix(line, "|") {
				return fmt.Errorf("%sexpected a table row in Items", at)
			}
			cells := splitRow(line)
			if header == nil {
				header = cells
				continue
			}
			if isRule(cells) {
				continue
			}
			if len(cells) != len(header) {
				return fmt.Errorf("%s%d cells, but the header has %d", at, len(cells), len(header))
			}
			item := map[string]any{}
			for k, h := range header {
				if cells[k] == "" {
					continue
				}
				v, err := typed(h, cells[k])
				if err != nil {
					return fmt.Errorf("%s%w", at, err)
				}
				item[h] = v
			}
			items = append(items, item)
		case strings.HasPrefix(line, "- "):
			k, v, ok := strings.Cut(line[2:], ":")
			k, v = strings.TrimSpace(k), strings.TrimSpace(v)
			if !ok || k == "" {
				return fmt.Errorf("%sexpected \"- field: value\"", at)
			}
			if _, dup := section[k]; dup {
				return fmt.Errorf("%sfield %q appears twice", at, k)
			}
			if k == "address" {
				section[k], block = v, k
				continue
			}
			if v == "" {
				continue
			}
			tv, err := typed(k, v)
			if err != nil {
				return fmt.Errorf("%s%w", at, err)
			}
			section[k] = tv
		default:
			return fmt.Errorf("%scannot read %q (free text belongs under \"## Notes\")", at, line)
		}
	}
	if len(items) > 0 {
		root["items"] = items
	}
	b, err := json.Marshal(root)
	if err != nil {
		return err
	}
	return DecodeJSON(strings.NewReader(string(b)), s)
}

// typed converts the few non-text fields; everything else stays a string, so
// postcodes and HS codes keep their leading zeros.
func typed(key, v string) (any, error) {
	switch key {
	case "gross_weight_g", "unit_weight_g", "quantity":
		n, err := strconv.Atoi(v)
		if err != nil {
			return nil, fmt.Errorf("%s: %q is not a whole number", key, v)
		}
		return n, nil
	case "unit_value_eur", "insured_value_eur":
		f, err := strconv.ParseFloat(v, 64)
		if err != nil {
			return nil, fmt.Errorf("%s: %q is not a number like 15.50", key, v)
		}
		return f, nil
	case "options", "documents":
		return SplitList(v), nil
	}
	return v, nil
}

func SplitList(v string) []string {
	var out []string
	for _, p := range strings.Split(v, ",") {
		if p = strings.TrimSpace(p); p != "" {
			out = append(out, p)
		}
	}
	return out
}

func splitRow(line string) []string {
	line = strings.TrimSuffix(strings.TrimPrefix(line, "|"), "|")
	parts := strings.Split(line, "|")
	for i := range parts {
		parts[i] = strings.TrimSpace(parts[i])
	}
	return parts
}

var ruleCell = regexp.MustCompile(`^:?-+:?$`)

func isRule(cells []string) bool {
	for _, c := range cells {
		if !ruleCell.MatchString(c) {
			return false
		}
	}
	return true
}

func Keys(m map[string]string) string {
	k := make([]string, 0, len(m))
	for x := range m {
		k = append(k, x)
	}
	sort.Strings(k)
	return strings.Join(k, ", ")
}
