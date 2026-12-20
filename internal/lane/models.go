package lane

import (
	"errors"
	"fmt"
	"github.com/tidefox/gh-hyperion/internal/driver"
	"slices"
	"strings"

	"github.com/tidefox/gh-hyperion/internal/adapter"
	"github.com/tidefox/gh-hyperion/internal/agentctx"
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

// ModelAuto is the value of --model / HYPERION_MODEL / foreman model=auto that opts a run
// into deterministic model-class routing and escalation on repeated failure.
const ModelAuto = "auto"

// ModelLabelPrefix is the prefix of an item label that pins a lane's model or class
// (for example, "model:large" or "model:claude-opus-5-5").
const ModelLabelPrefix = "model:"

// ModelSource names how a lane's model was chosen.
const (
	ModelSourceSelf       = "self"
	ModelSourcePinned     = "pinned"
	ModelSourceLabelModel = "label_model"
	ModelSourceLabelClass = "label_class"
	ModelSourceRouted     = "routed"
)

// IsModelAuto reports whether s asks for automatic model-class routing ("auto",
// case-insensitive, ignoring surrounding spaces).
func IsModelAuto(s string) bool {
	return strings.EqualFold(strings.TrimSpace(s), ModelAuto)
}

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
		d, err := driver.Get(h)
		if err != nil {
			return "", err
		}
		bin := d.Binary()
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
			if strings.EqualFold(val, ModelClassPinned) || IsModelAuto(val) {
				return "", false, false, fmt.Errorf("invalid model label %q: %q is not a model class or model name", raw, strings.ToLower(val))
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

// RouteInput holds the item facts the deterministic model-class routing rule reads.
type RouteInput struct {
	Size       string               // board Size: XS, S, M, L, XL
	Type       string               // commit type: feat, fix, docs, chore, ...
	ItemClass  string               // hyperion block class: routine or architecture
	Paths      []string             // predicted paths (repository-relative)
	Codeowners *agentctx.Codeowners // CODEOWNERS at project.base (nil if absent)
	RepoFiles  []string             // optional file list at project.base for directory CODEOWNERS checks
}

// RouteDecision is the deterministic model-class routing rule's result for one item.
type RouteDecision struct {
	Class    string // default class picked by the rule: small, medium, or large
	MinClass string // minimum class allowed by the rule (planner proposals below this are refused)
	Reason   string // short human-readable explanation of why Class was chosen
}

// IsADRPath reports whether relPath touches an ADR directory (a path segment named "adr" or
// "adrs", ignoring case, such as "docs/adr/0018-foo.md" or "docs/adr").
func IsADRPath(relPath string) bool {
	p := strings.TrimSuffix(strings.TrimPrefix(strings.TrimSpace(relPath), "./"), "/")
	if p == "" || p == "." {
		return false
	}
	for _, seg := range strings.Split(p, "/") {
		if strings.EqualFold(seg, "adr") || strings.EqualFold(seg, "adrs") {
			return true
		}
	}
	return false
}

// PathCodeOwned reports whether predicted path relPath is owned by CODEOWNERS (at
// project.base). When repoFiles is provided, directory predictions check every file under
// that directory as well as a synthetic child for new files in it.
func PathCodeOwned(co *agentctx.Codeowners, relPath string, repoFiles []string) bool {
	if co == nil || !co.Present {
		return false
	}
	raw := strings.TrimSpace(relPath)
	p := strings.TrimSuffix(strings.TrimPrefix(raw, "./"), "/")
	if p == "" {
		return false
	}
	if p == "." {
		if len(repoFiles) > 0 {
			for _, f := range repoFiles {
				if len(co.OwnersFor(f)) > 0 {
					return true
				}
			}
			return false
		}
		return co.HasOwners()
	}
	if len(repoFiles) > 0 {
		prefix := p + "/"
		isFile := false
		isDir := false
		for _, f := range repoFiles {
			if f == p {
				isFile = true
				break
			}
			if strings.HasPrefix(f, prefix) {
				isDir = true
				if len(co.OwnersFor(f)) > 0 {
					return true
				}
			}
		}
		if isFile {
			return len(co.OwnersFor(p)) > 0
		}
		if isDir {
			return len(co.OwnersFor(prefix+"_")) > 0
		}
	}
	if strings.HasSuffix(raw, "/") {
		return len(co.OwnersFor(p+"/_")) > 0
	}
	return len(co.OwnersFor(p)) > 0 || len(co.OwnersFor(p+"/_")) > 0
}

// RouteModelClass chooses a model class deterministically from the item:
//  1. Size: XS/S -> small, M -> medium, L/XL -> large (empty or unknown defaults to medium).
//  2. docs or chore commit types move one class down (large -> medium, medium -> small).
//  3. An architecture item (class = "architecture"), an ADR path, or a code-owned predicted
//     path requires at least large, overriding any lower size or docs/chore step-down.
func RouteModelClass(in RouteInput) RouteDecision {
	if strings.EqualFold(strings.TrimSpace(in.ItemClass), ClassArchitecture) {
		return RouteDecision{
			Class:    ModelClassLarge,
			MinClass: ModelClassLarge,
			Reason:   "architecture item (at least large)",
		}
	}
	for _, p := range in.Paths {
		if IsADRPath(p) {
			return RouteDecision{
				Class:    ModelClassLarge,
				MinClass: ModelClassLarge,
				Reason:   fmt.Sprintf("ADR path %s (at least large)", p),
			}
		}
	}
	for _, p := range in.Paths {
		if PathCodeOwned(in.Codeowners, p, in.RepoFiles) {
			return RouteDecision{
				Class:    ModelClassLarge,
				MinClass: ModelClassLarge,
				Reason:   fmt.Sprintf("code-owned path %s (at least large)", p),
			}
		}
	}

	idx := 1 // medium default when size is empty or unknown
	sizeLabel := strings.ToUpper(strings.TrimSpace(in.Size))
	reason := "default size (medium)"
	switch sizeLabel {
	case "XS", "S":
		idx = 0
		reason = "size " + sizeLabel
	case "M":
		idx = 1
		reason = "size M"
	case "L", "XL":
		idx = 2
		reason = "size " + sizeLabel
	}

	typ := strings.ToLower(strings.TrimSpace(in.Type))
	if (typ == "docs" || typ == "chore") && idx > 0 {
		idx--
		reason += ", " + typ + " one class down"
	}

	cls := ModelClasses[idx]
	return RouteDecision{
		Class:    cls,
		MinClass: cls,
		Reason:   reason,
	}
}

// CheckProposedModelClass validates a model class proposed by the planner (or recorded in an
// item's hyperion block) against the deterministic routing rule. It returns the canonical
// class name or an error when proposed is not a valid class or falls below the rule's
// minimum class for the item.
func CheckProposedModelClass(in RouteInput, proposed string) (string, error) {
	canon, ok := IsModelClass(proposed)
	if !ok {
		return "", fmt.Errorf("unknown model class %q (use %s)", proposed, strings.Join(ModelClasses, ", "))
	}
	rd := RouteModelClass(in)
	if slices.Index(ModelClasses, canon) < slices.Index(ModelClasses, rd.MinClass) {
		return "", fmt.Errorf("proposed model class %q breaks routing rule (requires at least %s: %s)", canon, rd.MinClass, rd.Reason)
	}
	return canon, nil
}

// NextModelClass returns the next strictly higher mapped model class and concrete model for
// harness above currentClass (small -> medium -> large, respecting MapModelClass fallback
// when an intermediate class is unmapped). It returns ok=false when currentClass is pinned,
// already large, unknown, or no strictly higher mapped model differs from currentModel.
func NextModelClass(models adapter.Models, harness, currentClass, currentModel string) (model, class string, ok bool) {
	canon, valid := IsModelClass(currentClass)
	if !valid {
		return "", "", false
	}
	curIdx := slices.Index(ModelClasses, canon)
	if curIdx < 0 || curIdx >= len(ModelClasses)-1 {
		return "", "", false
	}
	target := ModelClasses[curIdx+1]
	m, mappedClass, err := MapModelClass(models, harness, target)
	if err != nil {
		return "", "", false
	}
	mappedIdx := slices.Index(ModelClasses, mappedClass)
	if mappedIdx <= curIdx {
		return "", "", false
	}
	if strings.TrimSpace(currentModel) != "" && m == strings.TrimSpace(currentModel) {
		return "", "", false
	}
	return m, mappedClass, true
}

// ModelInput is everything ResolveModel reads to pick a lane's model and class.
type ModelInput struct {
	Self          bool           // true for hyp claim --self (operator-run lane)
	PinnedModel   string         // --model or $HYPERION_MODEL (session model for --self, "auto" to route, else run pin)
	Harness       string         // chosen harness ("claude" or "agy"); unused when pinned
	Models        adapter.Models // adapter's [models] table (including opt-in Route)
	ItemLabels    []string       // GitHub issue labels
	SpecLabels    []string       // labels from the item's hyperion block
	Route         RouteInput     // item facts for opt-in routing
	ProposedClass string         // optional planner-proposed class from the item's hyperion block
}

// ModelChoice is the resolved concrete model and class for a lane.
type ModelChoice struct {
	Model          string // concrete model name passed to the harness and attribution trailer
	Class          string // "small", "medium", "large", or "pinned"
	RequestedClass string // original class before fallback, when class-based
	Source         string // ModelSourceSelf, ModelSourcePinned, ModelSourceLabelModel, ModelSourceLabelClass, or ModelSourceRouted
	Routed         bool   // true only when opt-in routing (model=auto or [models] route = true) chose this lane's model
	RouteReason    string // explanation of the routing decision when Routed is true
}

// ResolveModel chooses the concrete model and class for a lane. Pinned is the default and is
// never second-guessed:
//  1. --self uses the session's model (PinnedModel) with class "pinned" ("auto" is refused).
//  2. A run-level named model (PinnedModel, from --model / $HYPERION_MODEL / foreman model=<name>,
//     other than "auto") uses that model for every lane with class "pinned".
//  3. Otherwise, an item label "model:<class or name>" pins that item: a concrete name runs
//     as-is with class "pinned"; a class (small, medium, large) maps through [models.<harness>]
//     with nearest-mapped fallback. Pinned items never escalate.
//  4. Otherwise, when routing is opted in (PinnedModel == "auto" or Models.Route == true),
//     RouteModelClass picks the class deterministically (checking ProposedClass against the
//     rule if present) and maps it through [models.<harness>], setting Routed = true.
//  5. Without any of the above, claiming refuses because no model was specified.
func ResolveModel(in ModelInput) (ModelChoice, error) {
	if in.Self {
		if IsModelAuto(in.PinnedModel) {
			return ModelChoice{}, errors.New("--self requires the session's concrete model, not \"auto\"")
		}
		if err := CheckModel(in.PinnedModel); err != nil {
			return ModelChoice{}, err
		}
		return ModelChoice{
			Model:  in.PinnedModel,
			Class:  ModelClassPinned,
			Source: ModelSourceSelf,
		}, nil
	}
	if strings.TrimSpace(in.PinnedModel) != "" && !IsModelAuto(in.PinnedModel) {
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
	if IsModelAuto(in.PinnedModel) || in.Models.Route {
		rd := RouteModelClass(in.Route)
		chosenClass := rd.Class
		reason := rd.Reason
		if strings.TrimSpace(in.ProposedClass) != "" {
			prop, err := CheckProposedModelClass(in.Route, in.ProposedClass)
			if err != nil {
				return ModelChoice{}, err
			}
			chosenClass = prop
			if prop != rd.Class {
				reason = fmt.Sprintf("proposed %s (rule %s: %s)", prop, rd.Class, rd.Reason)
			}
		}
		m, mappedClass, err := MapModelClass(in.Models, in.Harness, chosenClass)
		if err != nil {
			return ModelChoice{}, err
		}
		return ModelChoice{
			Model:          m,
			Class:          mappedClass,
			RequestedClass: chosenClass,
			Source:         ModelSourceRouted,
			Routed:         true,
			RouteReason:    reason,
		}, nil
	}
	return ModelChoice{}, errors.New("no model: set HYPERION_MODEL, pass --model (or --model auto / [models] route = true), or label the item model:<class or name>; the attribution trailer names the model that ran")
}
