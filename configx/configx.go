// Package configx 基于 viper 提供结构体驱动的配置加载、环境变量覆盖、递归规整/校验与严格 YAML 未知键校验。
// 各基础设施子包（server、logger、database）自持配置段结构体、默认值与校验，业务项目在自身包内组合并调用本包加载。
package configx

import (
	"bytes"
	"encoding"
	"errors"
	"fmt"
	"maps"
	"os"
	"reflect"
	"slices"
	"strings"
	"time"

	"github.com/spf13/viper"
	"go.yaml.in/yaml/v4"
)

// Normalizer 配置结构体可选实现的规整接口；Load / LoadSection 在反序列化后、校验前按自底向上顺序递归调用。
type Normalizer interface {
	Normalize()
}

// Validator 配置结构体可选实现的校验接口；Load / LoadSection 在规整后按自底向上顺序递归调用。
type Validator interface {
	Validate() error
}

// Options 控制环境变量前缀与额外放行的 YAML 键名。
type Options struct {
	// EnvPrefix 环境变量前缀（不含末尾下划线），例如 "APP" 对应 APP_DATABASE_DSN 覆盖 database.dsn。
	EnvPrefix string
	// ExtraKnownKeys 附加放行的额外点分 YAML 键名（例如平滑迁移期的遗留配置键），其余未知键一律 fail-fast 报错。
	ExtraKnownKeys []string
}

// Load 读取并校验完整配置：T 必须是结构体值类型（不可为指针）。
// 以 defaults 声明全部默认键值，path 非空时校验 YAML 未知键并覆盖，再叠加环境变量，
// 最后递归对嵌套/squash 配置段及顶层结构体依次调用 Normalize 与 Validate。
func Load[T any](path string, defaults T, opts Options) (*T, error) {
	if err := requireStructType(reflect.TypeFor[T]()); err != nil {
		return nil, err
	}

	v, schema := newViper("", defaults, opts.EnvPrefix)
	if path != "" {
		data, err := os.ReadFile(path)
		if err != nil {
			return nil, fmt.Errorf("read config %s: %w", path, err)
		}
		if err := validateYAMLBytes(data, schema, opts.ExtraKnownKeys); err != nil {
			return nil, err
		}
		v.SetConfigType("yaml")
		if err := v.ReadConfig(bytes.NewReader(data)); err != nil {
			return nil, fmt.Errorf("read config %s: %w", path, err)
		}
	}

	cfg := defaults
	if err := v.Unmarshal(&cfg); err != nil {
		return nil, fmt.Errorf("unmarshal config: %w", err)
	}
	normalizeTree(reflect.ValueOf(&cfg))
	if err := validateTree(reflect.ValueOf(&cfg)); err != nil {
		return nil, err
	}
	return &cfg, nil
}

// LoadSection 仅读取并校验指定顶层配置段（如 "database"，不支持嵌套点分段名），忽略文件中其余配置段，
// 但仍对目标段内部执行严格 YAML 未知键校验；不依赖文件扩展名，供 -migrate-only 或独立子命令使用。
func LoadSection[S any](path, section string, defaults S, opts Options) (S, error) {
	var zero S
	if err := requireStructType(reflect.TypeFor[S]()); err != nil {
		return zero, err
	}

	section = strings.ToLower(strings.TrimSpace(section))
	if section == "" {
		return zero, errors.New("configx: section name is required")
	}
	if strings.Contains(section, ".") {
		return zero, fmt.Errorf("configx: nested section %q is not supported (must be a top-level section)", section)
	}

	v, schema := newViper(section, defaults, opts.EnvPrefix)
	if path != "" {
		data, err := os.ReadFile(path)
		if err != nil {
			return zero, fmt.Errorf("read config %s: %w", path, err)
		}
		if err := validateYAMLSection(data, section, schema, opts.ExtraKnownKeys); err != nil {
			return zero, err
		}
		v.SetConfigType("yaml")
		if err := v.ReadConfig(bytes.NewReader(data)); err != nil {
			return zero, fmt.Errorf("read config %s: %w", path, err)
		}
	}

	wrapperType := reflect.StructOf([]reflect.StructField{{
		Name: "Section",
		Type: reflect.TypeFor[S](),
		Tag:  reflect.StructTag(fmt.Sprintf(`mapstructure:%q`, section)),
	}})
	wrapper := reflect.New(wrapperType)
	wrapper.Elem().Field(0).Set(reflect.ValueOf(defaults))

	if err := v.Unmarshal(wrapper.Interface()); err != nil {
		return zero, fmt.Errorf("unmarshal %s config: %w", section, err)
	}
	cfg := wrapper.Elem().Field(0).Interface().(S)
	normalizeTree(reflect.ValueOf(&cfg))
	if err := validateTree(reflect.ValueOf(&cfg)); err != nil {
		return zero, err
	}
	return cfg, nil
}

// AllKeys 返回配置结构体对应的全部小写点分键名（已排序）。
func AllKeys(defaults any) []string {
	schema := collectSchema("", defaults)
	return slices.Clone(schema.keys)
}

// ValidateYAMLKeys 校验 YAML 字节流中不包含 knownKeys 之外的任何键（含 null 值与空映射）。
func ValidateYAMLKeys(data []byte, knownKeys []string) error {
	return validateYAMLBytes(data, keySchema{}, knownKeys)
}

// YAMLKeys 解析 YAML 字节流并返回所有叶子配置键（小写点分格式，已排序；空映射视为自身键）。
func YAMLKeys(data []byte) ([]string, error) {
	var raw map[string]any
	if err := yaml.Unmarshal(data, &raw); err != nil {
		return nil, fmt.Errorf("unmarshal yaml: %w", err)
	}
	var keys []string
	collectYAMLKeys("", raw, &keys)
	slices.Sort(keys)
	return keys, nil
}

func collectYAMLKeys(prefix string, m map[string]any, out *[]string) {
	for _, k := range slices.Sorted(maps.Keys(m)) {
		lower := strings.ToLower(k)
		full := lower
		if prefix != "" {
			full = prefix + "." + lower
		}
		if sub, ok := m[k].(map[string]any); ok && len(sub) > 0 {
			collectYAMLKeys(full, sub, out)
			continue
		}
		*out = append(*out, full)
	}
}

func requireStructType(t reflect.Type) error {
	if t == nil || t.Kind() != reflect.Struct {
		return fmt.Errorf("configx: target config type must be a non-pointer struct, got %v", t)
	}
	return nil
}

type defaultEntry struct {
	key string
	val any
}

type keySchema struct {
	entries     []defaultEntry
	keys        []string
	mapPrefixes map[string]bool
}

func validateYAMLBytes(data []byte, schema keySchema, extraKnownKeys []string) error {
	knownLeaves, knownPrefixes := buildKnownSets(schema.keys, extraKnownKeys)
	var raw map[string]any
	if err := yaml.Unmarshal(data, &raw); err != nil {
		return fmt.Errorf("unmarshal config: %w", err)
	}
	return walkYAMLSettings("", raw, knownLeaves, knownPrefixes, schema.mapPrefixes)
}

func validateYAMLSection(data []byte, section string, schema keySchema, extraKnownKeys []string) error {
	var raw map[string]any
	if err := yaml.Unmarshal(data, &raw); err != nil {
		return fmt.Errorf("unmarshal config: %w", err)
	}
	knownLeaves, knownPrefixes := buildKnownSets(schema.keys, extraKnownKeys)
	for k, v := range raw {
		if strings.ToLower(k) != section {
			continue
		}
		sub, ok := v.(map[string]any)
		if !ok {
			if v == nil {
				return nil
			}
			return fmt.Errorf("unmarshal config: section %q must be a mapping", section)
		}
		return walkYAMLSettings(section, sub, knownLeaves, knownPrefixes, schema.mapPrefixes)
	}
	return nil
}

func buildKnownSets(baseKeys, extraKnownKeys []string) (knownLeaves, knownPrefixes map[string]bool) {
	knownLeaves = make(map[string]bool, len(baseKeys)+len(extraKnownKeys))
	knownPrefixes = make(map[string]bool)
	addKey := func(rawKey string) {
		key := strings.ToLower(strings.TrimSpace(rawKey))
		if key == "" {
			return
		}
		knownLeaves[key] = true
		parts := strings.Split(key, ".")
		for i := 1; i < len(parts); i++ {
			knownPrefixes[strings.Join(parts[:i], ".")] = true
		}
	}
	for _, k := range baseKeys {
		addKey(k)
	}
	for _, k := range extraKnownKeys {
		addKey(k)
	}
	return knownLeaves, knownPrefixes
}

func walkYAMLSettings(prefix string, m map[string]any, knownLeaves, knownPrefixes, mapPrefixes map[string]bool) error {
	keys := slices.Sorted(maps.Keys(m))
	for _, k := range keys {
		lower := strings.ToLower(k)
		full := lower
		if prefix != "" {
			full = prefix + "." + lower
		}
		if sub, ok := m[k].(map[string]any); ok {
			// map 字段允许承载任意动态键值对（包括空映射），不再向下按静态结构校验子键。
			if mapPrefixes[full] {
				continue
			}
			if !knownPrefixes[full] {
				return fmt.Errorf("unmarshal config: unknown config key %q", full)
			}
			if err := walkYAMLSettings(full, sub, knownLeaves, knownPrefixes, mapPrefixes); err != nil {
				return err
			}
			continue
		}
		if !knownLeaves[full] && !knownPrefixes[full] {
			return fmt.Errorf("unmarshal config: unknown config key %q", full)
		}
	}
	return nil
}

func newViper(prefix string, defaults any, envPrefix string) (*viper.Viper, keySchema) {
	v := viper.New()
	schema := collectSchema(prefix, defaults)
	for _, e := range schema.entries {
		v.SetDefault(e.key, e.val)
	}

	if envPrefix != "" {
		v.SetEnvPrefix(envPrefix)
	}
	v.SetEnvKeyReplacer(strings.NewReplacer(".", "_"))
	v.AutomaticEnv()
	return v, schema
}

var (
	timeType            = reflect.TypeFor[time.Time]()
	textUnmarshalerType = reflect.TypeFor[encoding.TextUnmarshaler]()
)

func collectSchema(prefix string, src any) keySchema {
	val := reflect.ValueOf(src)
	if val.Kind() == reflect.Pointer {
		if val.IsNil() {
			val = reflect.Zero(val.Type().Elem())
		} else {
			val = val.Elem()
		}
	}
	if val.Kind() != reflect.Struct {
		panic(fmt.Sprintf("configx: defaults must be a struct, got %T", src))
	}

	schema := keySchema{mapPrefixes: make(map[string]bool)}
	walkStructSchema(prefix, val, true, &schema)
	slices.Sort(schema.keys)
	return schema
}

func walkStructSchema(prefix string, val reflect.Value, registerDefaults bool, out *keySchema) {
	t := val.Type()
	for i := range t.NumField() {
		sf := t.Field(i)
		if !sf.IsExported() {
			continue
		}
		name, squash, skip := parseMapstructureTag(sf)
		if skip {
			continue
		}

		fv := val.Field(i)
		if squash {
			subVal, subReg := derefStructField(fv, registerDefaults)
			if subVal.IsValid() {
				walkStructSchema(prefix, subVal, subReg, out)
			}
			continue
		}

		key := name
		if prefix != "" {
			key = prefix + "." + name
		}

		if subVal, subReg := derefStructField(fv, registerDefaults); subVal.IsValid() {
			walkStructSchema(key, subVal, subReg, out)
			continue
		}
		if fv.Kind() == reflect.Map {
			out.mapPrefixes[key] = true
		}
		out.keys = append(out.keys, key)
		if registerDefaults {
			out.entries = append(out.entries, defaultEntry{key: key, val: fv.Interface()})
		}
	}
}

// derefStructField 判断字段是否为嵌套配置结构体（或其指针）；
// 对 nil 结构体指针返回零值用于收集完整合法键集合，同时关闭该子树 SetDefault 以保留原 nil 默认值。
func derefStructField(fv reflect.Value, registerDefaults bool) (reflect.Value, bool) {
	ft := fv.Type()
	if isNestedConfigStruct(ft) {
		return fv, registerDefaults
	}
	if ft.Kind() == reflect.Pointer && isNestedConfigStruct(ft.Elem()) {
		if fv.IsNil() {
			return reflect.Zero(ft.Elem()), false
		}
		return fv.Elem(), registerDefaults
	}
	return reflect.Value{}, registerDefaults
}

func parseMapstructureTag(sf reflect.StructField) (name string, squash, skip bool) {
	tag := sf.Tag.Get("mapstructure")
	parts := strings.Split(tag, ",")
	rawName := strings.TrimSpace(parts[0])
	if rawName == "-" {
		return "", false, true
	}
	name = strings.ToLower(rawName)
	for _, opt := range parts[1:] {
		if strings.TrimSpace(opt) == "squash" {
			squash = true
		}
	}
	if name == "" && !squash {
		name = strings.ToLower(sf.Name)
	}
	return name, squash, false
}

func isNestedConfigStruct(t reflect.Type) bool {
	if t.Kind() != reflect.Struct {
		return false
	}
	if t == timeType || t.Implements(textUnmarshalerType) || reflect.PointerTo(t).Implements(textUnmarshalerType) {
		return false
	}
	return true
}

// normalizeTree 自底向上递归调用嵌套配置结构体的 Normalize 方法。
func normalizeTree(ptr reflect.Value) {
	if ptr.Kind() != reflect.Pointer || ptr.IsNil() {
		return
	}
	elem := ptr.Elem()
	if !isNestedConfigStruct(elem.Type()) {
		return
	}
	for i := range elem.NumField() {
		sf := elem.Type().Field(i)
		if !sf.IsExported() {
			continue
		}
		if _, _, skip := parseMapstructureTag(sf); skip {
			continue
		}
		fv := elem.Field(i)
		if fv.Kind() == reflect.Pointer {
			if !fv.IsNil() && isNestedConfigStruct(fv.Type().Elem()) {
				normalizeTree(fv)
			}
			continue
		}
		if isNestedConfigStruct(fv.Type()) && fv.CanAddr() {
			normalizeTree(fv.Addr())
		}
	}
	if n, ok := reflect.TypeAssert[Normalizer](ptr); ok {
		n.Normalize()
	}
}

// validateTree 自底向上递归调用嵌套配置结构体的 Validate 方法，遇第一个错误即返回。
func validateTree(ptr reflect.Value) error {
	if ptr.Kind() != reflect.Pointer || ptr.IsNil() {
		return nil
	}
	elem := ptr.Elem()
	if !isNestedConfigStruct(elem.Type()) {
		return nil
	}
	for i := range elem.NumField() {
		sf := elem.Type().Field(i)
		if !sf.IsExported() {
			continue
		}
		if _, _, skip := parseMapstructureTag(sf); skip {
			continue
		}
		fv := elem.Field(i)
		if fv.Kind() == reflect.Pointer {
			if !fv.IsNil() && isNestedConfigStruct(fv.Type().Elem()) {
				if err := validateTree(fv); err != nil {
					return err
				}
			}
			continue
		}
		if isNestedConfigStruct(fv.Type()) && fv.CanAddr() {
			if err := validateTree(fv.Addr()); err != nil {
				return err
			}
		}
	}
	if val, ok := reflect.TypeAssert[Validator](ptr); ok {
		return val.Validate()
	}
	return nil
}
