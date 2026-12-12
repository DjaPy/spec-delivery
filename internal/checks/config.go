package checks

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"regexp"
	"slices"
	"strings"
	"time"
	"unicode"

	"go.yaml.in/yaml/v3"

	"github.com/djapy/spec-delivery/internal/agents"
	"github.com/djapy/spec-delivery/internal/project"
)

const (
	ConfigFile     = "sdd.yaml"
	defaultTimeout = 10 * time.Minute

	corruptErr = "конфиг проверок испорчен: %w"
	readErr    = "конфиг проверок: %w"
)

type Level string

const (
	LevelFast Level = "fast"
	LevelFull Level = "full"
)

var Levels = []Level{LevelFast, LevelFull}

var ErrBadLevel = errors.New("набор проверок — fast или full")

func ParseLevel(s string) (Level, error) {
	level := Level(s)
	if !slices.Contains(Levels, level) {
		return "", ErrBadLevel
	}
	return level, nil
}

type Check struct {
	Name    string
	Run     string
	Timeout time.Duration
}

type Reviewer struct {
	Agent agents.ID `yaml:"agent"`
	Model string    `yaml:"model"`
}

type ReviewConfig struct {
	Spec  Reviewer `yaml:"spec"`
	Code  Reviewer `yaml:"code"`
	Tests Reviewer `yaml:"tests"`
}

type Config struct {
	Fast   []Check
	Full   []Check
	Review ReviewConfig
}

func (c Config) Set(level Level) []Check {
	if level == LevelFull {
		return c.Full
	}
	return c.Fast
}

type fileConfig struct {
	Checks struct {
		Fast []fileCheck `yaml:"fast"`
		Full []fileCheck `yaml:"full"`
	} `yaml:"checks"`
	Review ReviewConfig `yaml:"review"`
}

type fileCheck struct {
	Name    string `yaml:"name"`
	Run     string `yaml:"run"`
	Timeout string `yaml:"timeout"`
}

var validName = regexp.MustCompile(`^[a-z0-9-]+$`)

// YAML errors name the Go types; users need the key and line number.
var (
	unknownField = regexp.MustCompile(`^line (\d+): field (.+) not found in type`)
	badType      = regexp.MustCompile(`^line (\d+): cannot unmarshal`)
)

// Load leaves both check sets unconfigured if the file is missing or empty.
func Load(fsys fs.FS) (Config, error) {
	data, err := project.ReadFile(fsys, ConfigFile)
	if errors.Is(err, fs.ErrNotExist) {
		return Config{}, nil
	}
	if err != nil {
		return Config{}, fmt.Errorf(readErr, err)
	}
	cfg, err := Parse(data)
	return cfg, err
}

// Parse validates configuration already read from the tree used for the run.
func Parse(data []byte) (Config, error) {
	var file fileConfig
	dec := yaml.NewDecoder(bytes.NewReader(data))
	dec.KnownFields(true)
	err := dec.Decode(&file)
	if errors.Is(err, io.EOF) {
		return Config{}, nil
	}
	if err != nil {
		return Config{}, corrupt(decodeReason(err), err)
	}
	var extra yaml.Node
	err = dec.Decode(&extra)
	if !errors.Is(err, io.EOF) {
		return Config{}, corrupt("ожидается один документ YAML", err)
	}
	var document yaml.Node
	err = yaml.Unmarshal(data, &document)
	if err != nil {
		return Config{}, corrupt("не разбирается как YAML", err)
	}
	err = validateScalars(&document)
	if err != nil {
		return Config{}, err
	}

	fast, err := parseSet(LevelFast, file.Checks.Fast)
	if err != nil {
		return Config{}, err
	}
	full, err := parseSet(LevelFull, file.Checks.Full)
	if err != nil {
		return Config{}, err
	}
	cfg := Config{Fast: fast, Full: full, Review: file.Review}
	return cfg, nil
}

// validateScalars decodes into an interface to preserve scalar types and
// respect YAML merge precedence.
func validateScalars(document *yaml.Node) error {
	var raw any
	if err := document.Decode(&raw); err != nil {
		return corrupt("не разбирается как YAML", err)
	}
	root, ok := raw.(map[string]any)
	if !ok {
		return corrupt("неверный тип конфига", nil)
	}
	if err := validateReview(root); err != nil {
		return err
	}
	value, exists := root["checks"]
	if !exists {
		return nil
	}
	sets, ok := value.(map[string]any)
	if !ok {
		return corrupt("checks: неверный тип значения", nil)
	}
	for _, level := range Levels {
		value, exists = sets[string(level)]
		if !exists {
			continue
		}
		if err := validateSetTypes(level, value); err != nil {
			return err
		}
	}
	return nil
}

func validateReview(root map[string]any) error {
	value, exists := root["review"]
	if !exists {
		return nil
	}
	fields, ok := value.(map[string]any)
	if !ok {
		return corrupt("review: неверный тип значения", nil)
	}
	for _, focus := range []string{"spec", "code", "tests"} {
		raw, exists := fields[focus]
		if !exists {
			continue
		}
		setting, ok := raw.(map[string]any)
		if !ok {
			return corrupt("review."+focus+": нужны настройки исполнителя", nil)
		}
		if err := validateReviewer("review."+focus, setting); err != nil {
			return err
		}
	}
	return nil
}

func validateReviewer(where string, setting map[string]any) error {
	if raw, exists := setting["agent"]; exists {
		name, ok := raw.(string)
		if !ok {
			return corrupt(where+".agent: нужно имя исполнителя", nil)
		}
		if _, err := agents.ParseID(name); err != nil {
			return corrupt(where+".agent: "+err.Error(), err)
		}
	}
	if raw, exists := setting["model"]; exists {
		name, ok := raw.(string)
		if !ok || strings.TrimSpace(name) == "" || strings.ContainsFunc(name, unicode.IsControl) {
			return corrupt(where+".model: нужно непустое имя модели", nil)
		}
	}
	return nil
}

// validateSetTypes validates each check's field types separately from the
// structure of the set.
func validateSetTypes(level Level, value any) error {
	list, ok := value.([]any)
	if !ok {
		return corrupt(fmt.Sprintf("checks.%s: неверный тип набора", level), nil)
	}
	for _, item := range list {
		fields, valid := item.(map[string]any)
		if !valid {
			return corrupt(fmt.Sprintf("checks.%s: неверный тип проверки", level), nil)
		}
		for _, key := range []string{"name", "run", "timeout"} {
			field, exists := fields[key]
			if !exists {
				continue
			}
			text, valid := field.(string)
			if !valid || (key == "timeout" && text == "") {
				return corrupt(fmt.Sprintf("checks.%s: неверное значение %s", level, key), nil)
			}
		}
	}
	return nil
}

func parseSet(level Level, list []fileCheck) ([]Check, error) {
	set := make([]Check, 0, len(list))
	for i, fc := range list {
		where := fmt.Sprintf("checks.%s[%d]", level, i)
		if fc.Name != "" {
			where = fmt.Sprintf("checks.%s «%s»", level, fc.Name)
		}
		c, err := parseCheck(where, fc)
		if err != nil {
			return nil, err
		}
		taken := slices.ContainsFunc(set, func(prev Check) bool { return prev.Name == c.Name })
		if taken {
			return nil, corrupt(where+": имя повторяется", nil)
		}
		set = append(set, c)
	}
	return set, nil
}

func parseCheck(where string, fc fileCheck) (Check, error) {
	switch {
	case fc.Name == "":
		return Check{}, corrupt(where+": пустое имя", nil)
	case !validName.MatchString(fc.Name):
		return Check{}, corrupt(where+": имя — строчные латинские буквы, цифры и -", nil)
	case strings.TrimSpace(fc.Run) == "":
		return Check{}, corrupt(where+": пустая команда", nil)
	}
	timeout := defaultTimeout
	if fc.Timeout != "" {
		d, err := time.ParseDuration(fc.Timeout)
		if err != nil || d <= 0 {
			reason := fmt.Sprintf("%s: таймаут «%s» — нужна длительность больше нуля вроде 90s или 15m",
				where, fc.Timeout)
			return Check{}, corrupt(reason, err)
		}
		timeout = d
	}
	c := Check{Name: fc.Name, Run: fc.Run, Timeout: timeout}
	return c, nil
}

func decodeReason(err error) string {
	typeErr, ok := errors.AsType[*yaml.TypeError](err)
	if !ok {
		return "не разбирается как YAML"
	}
	reasons := make([]string, 0, len(typeErr.Errors))
	for _, msg := range typeErr.Errors {
		field := unknownField.FindStringSubmatch(msg)
		typ := badType.FindStringSubmatch(msg)
		reason := "неверное значение"
		switch {
		case field != nil:
			reason = fmt.Sprintf("строка %s: неизвестный ключ «%s»", field[1], field[2])
		case typ != nil:
			reason = fmt.Sprintf("строка %s: неверный тип значения", typ[1])
		}
		reasons = append(reasons, reason)
	}
	joined := strings.Join(reasons, "; ")
	return joined
}

// corrupt starts the message with prose rather than the filename, because
// fang capitalizes the first word of an error and would turn it into Sdd.yaml.
func corrupt(reason string, err error) error {
	reason = strings.Map(func(r rune) rune {
		if unicode.IsControl(r) || unicode.In(r, unicode.Bidi_Control) {
			return -1
		}
		return r
	}, reason)
	readErr := project.ReadError{Path: ConfigFile, Reason: reason, Err: err}
	return fmt.Errorf(corruptErr, readErr)
}
