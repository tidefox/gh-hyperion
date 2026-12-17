package lane

import (
	"errors"
	"fmt"
	"slices"
	"strings"

	"github.com/tidefox/gh-hyperion/internal/adapter"
	"github.com/tidefox/gh-hyperion/internal/lanerec"
)

// Model classes and the pinned sentinel recorded in lane records and journals.
const (
	ModelClassSmall  = lanerec.ModelClassSmall
	ModelClassMedium = lanerec.ModelClassMedium
	ModelClassLarge  = lanerec.ModelClassLarge
	ModelClassPinned = lanerec.ModelClassPinned
)

// ModelClasses lists the model classes in order from smallest to largest.
var ModelClasses = []string{ModelClassSmall, ModelClassMedium, ModelClassLarge}

// ModelLabelPrefix is the prefix of an item label that pins a lane's model or class
// (for example, "model:large" or "model:claude-opus-5-5").
const ModelLabelPrefix = "model:"

// ModelSource names how a lane's model was chosen.
const (
	ModelSourceSelf       = "self"
	ModelSourcePinned     = "pinned"
	ModelSourceLabelModel = "label_model"
	ModelSourceLabelClass = "label_class"
)

// IsModelClass reports whether s names one of the three model classes (small, medium, large),
// ignoring case and surrounding spaces, and returns its canonical lowercase spelling.
func IsModelClass(s string) (string, bool) {
	switch strings.ToLower(strings.TrimSpace(s)) {
	case ModelClassSmall:
		return ModelClassSmall, true
	case ModelClassMedium:
		return ModelClassMedium, true
	case ModelClassLarge:
		return ModelClassLarge, true
	default:
		return "", false
	}
}

// PickHarness returns the first harness in order whose binary lookPath finds.
func PickHarness(order []string, lookPath func(string) (string, error)) (string, error) {
	var missing []string
	for _, h := range order {
		bin, ok := map[string]string{"claude": "claude", "agy": "agy"}[h]
		if !ok {
			return "", fmt.Errorf("unknown harness %q", h)
		}
		if _, err := lookPath(bin); err != nil {
			missing = append(missing, bin)
			continue
		}
		return h, nil
	}
	return "", fmt.Errorf("no harness from harness.order is installed (looked for %s)", strings.Join(missing, ", "))
}

// MapModelClass maps class (small, medium or large) to a concrete model for harness using the
// adapter's [models] table. When harness does not map class directly, it falls back to the
// nearest mapped class for that harness (preferring the larger class on an equidistant tie
// when medium is unmapped and both small and large are mapped). It returns the concrete model
// name and the class that supplied it.
func MapModelClass(models adapter.Models, harness, class string) (model, mappedClass string, err error) {
	if !slices.Contains(adapter.Harnesses, harness) {
		return "", "", fmt.Errorf("unknown harness %q", harness)
	}
	canon, ok := IsModelClass(class)
	if !ok {
		return "", "", fmt.Errorf("unknown model class %q (use %s)", class, strings.Join(ModelClasses, ", "))
	}
	set := models.ForHarness(harness)
	byIdx := []string{strings.TrimSpace(set.Small), strings.TrimSpace(set.Medium), strings.TrimSpace(set.Large)}
	idx := slices.Index(ModelClasses, canon)

	check := func(i int) (string, string, bool) {
		if i < 0 || i >= len(byIdx) || byIdx[i] == "" {
			return "", "", false
		}
		return byIdx[i], ModelClasses[i], true
	}

	if m, c, ok := check(idx); ok {
		if err := CheckModel(m); err != nil {
			return "", "", fmt.Errorf("models.%s.%s: %w", harness, c, err)
		}
		return m, c, nil
	}
	for d := 1; d < len(ModelClasses); d++ {
		if m, c, ok := check(idx + d); ok {
			if err := CheckModel(m); err != nil {
				return "", "", fmt.Errorf("models.%s.%s: %w", harness, c, err)
			}
			return m, c, nil
		}
		if m, c, ok := check(idx - d); ok {
			if err := CheckModel(m); err != nil {
				return "", "", fmt.Errorf("models.%s.%s: %w", harness, c, err)
			}
			return m, c, nil
		}
	}
	return "", "", fmt.Errorf("harness %q maps no model classes in [models.%s]", harness, harness)
}

// ParseModelLabel inspects one or more label lists (such as an issue's labels and its
// hyperion block's labels) for a "model:<class or name>" label. Prefix matching is
// case-insensitive. Duplicate labels agreeing on the same class or model name are allowed;
// conflicting labels or a malformed label return an error.
func ParseModelLabel(labelSets ...[]string) (value string, isClass bool, found bool, err error) {
	var (
		chosen      string
		chosenClass bool
		seen        []string
	)
	for _, ls := range labelSets {
		for _, raw := range ls {
			l := strings.TrimSpace(raw)
			if len(l) < len(ModelLabelPrefix) || !strings.EqualFold(l[:len(ModelLabelPrefix)], ModelLabelPrefix) {
				continue
			}
			val := strings.TrimSpace(l[len(ModelLabelPrefix):])
			if val == "" {
				return "", false, false, fmt.Errorf("invalid model label %q: value after %q is empty", raw, ModelLabelPrefix)
			}
			if strings.EqualFold(val, ModelClassPinned) {
				return "", false, false, fmt.Errorf("invalid model label %q: %q is not a model class or model name", raw, ModelClassPinned)
			}
			var (
				canon   string
				asClass bool
			)
			if c, ok := IsModelClass(val); ok {
				canon, asClass = c, true
			} else {
				if err := CheckModel(val); err != nil {
					return "", false, false, fmt.Errorf("invalid model label %q: %w", raw, err)
				}
				canon = val
			}
			if !found {
				chosen, chosenClass, found = canon, asClass, true
				seen = append(seen, l)
				continue
			}
			if canon != chosen || asClass != chosenClass {
				seen = append(seen, l)
				return "", false, false, fmt.Errorf("conflicting model labels: %s", strings.Join(seen, ", "))
			}
		}
	}
	return chosen, chosenClass, found, nil
}

// ModelInput is everything ResolveModel reads to pick a lane's model and class.
type ModelInput struct {
	Self        bool           // true for hyp claim --self (operator-run lane)
	PinnedModel string         // --model or $HYPERION_MODEL (session model for --self, run pin otherwise)
	Harness     string         // chosen harness ("claude" or "agy"); unused when pinned
	Models      adapter.Models // adapter's [models] table
	ItemLabels  []string       // GitHub issue labels
	SpecLabels  []string       // labels from the item's hyperion block
}

// ModelChoice is the resolved concrete model and class for a lane.
type ModelChoice struct {
	Model          string // concrete model name passed to the harness and attribution trailer
	Class          string // "small", "medium", "large", or "pinned"
	RequestedClass string // original class before fallback, when Source == ModelSourceLabelClass
	Source         string // ModelSourceSelf, ModelSourcePinned, ModelSourceLabelModel, or ModelSourceLabelClass
}

// ResolveModel chooses the concrete model and class for a lane. Pinned is the default and is
// never second-guessed:
//  1. --self uses the session's model (PinnedModel) with class "pinned".
//  2. A run-level model (PinnedModel, from --model / $HYPERION_MODEL / foreman model=<name>)
//     uses that model for every lane with class "pinned".
//  3. Otherwise, an item label "model:<class or name>" pins that item: a concrete name runs
//     as-is with class "pinned"; a class (small, medium, large) maps through [models.<harness>]
//     with nearest-mapped fallback.
//  4. Without any of the above, claiming refuses because no model was specified.
func ResolveModel(in ModelInput) (ModelChoice, error) {
	if in.Self {
		if err := CheckModel(in.PinnedModel); err != nil {
			return ModelChoice{}, err
		}
		return ModelChoice{
			Model:  in.PinnedModel,
			Class:  ModelClassPinned,
			Source: ModelSourceSelf,
		}, nil
	}
	if strings.TrimSpace(in.PinnedModel) != "" {
		if err := CheckModel(in.PinnedModel); err != nil {
			return ModelChoice{}, err
		}
		return ModelChoice{
			Model:  in.PinnedModel,
			Class:  ModelClassPinned,
			Source: ModelSourcePinned,
		}, nil
	}
	val, isClass, found, err := ParseModelLabel(in.ItemLabels, in.SpecLabels)
	if err != nil {
		return ModelChoice{}, err
	}
	if found {
		if !isClass {
			return ModelChoice{
				Model:  val,
				Class:  ModelClassPinned,
				Source: ModelSourceLabelModel,
			}, nil
		}
		m, mappedClass, err := MapModelClass(in.Models, in.Harness, val)
		if err != nil {
			return ModelChoice{}, err
		}
		return ModelChoice{
			Model:          m,
			Class:          mappedClass,
			RequestedClass: val,
			Source:         ModelSourceLabelClass,
		}, nil
	}
	return ModelChoice{}, errors.New("no model: set HYPERION_MODEL, pass --model, or label the item model:<class or name>; the attribution trailer names the model that ran")
}
