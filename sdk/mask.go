package telltale

import (
	"bytes"
	"encoding/json"

	"github.com/flanksource/commons/logger"
)

const masked = "****"

// Mask removes recognizable secrets from text and JSON. JSON text is
// re-encoded only when a secret was masked in it, so text without secrets is
// returned exactly as it was.
func Mask(text string) string {
	var value any
	decoder := json.NewDecoder(bytes.NewBufferString(text))
	decoder.UseNumber()
	if json.Valid([]byte(text)) && decoder.Decode(&value) == nil {
		original, err := json.Marshal(value)
		if err == nil {
			if encoded, err := json.Marshal(maskJSON(value)); err == nil && !bytes.Equal(encoded, original) {
				return string(encoded)
			}
			return text
		}
	}
	return logger.StripSecrets(text)
}

func maskJSON(value any) any {
	switch v := value.(type) {
	case map[string]any:
		if name, ok := v["name"].(string); ok && logger.IsSensitiveLogKey(name) {
			if _, ok := v["value"]; ok {
				v["value"] = masked
			}
		}
		for key, nested := range v {
			if logger.IsSensitiveLogKey(key) {
				v[key] = masked
			} else {
				v[key] = maskJSON(nested)
			}
		}
	case []any:
		for i := range v {
			v[i] = maskJSON(v[i])
		}
	case string:
		return Mask(v)
	}
	return value
}

// MaskArgs masks command arguments. The first argument may be the executable
// name, allowing tool-specific flags such as mysql's -p to be recognized.
func MaskArgs(args []string) []string { return logger.StripSecretsFromArgs(args) }
