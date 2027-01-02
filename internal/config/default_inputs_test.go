package config

import (
	"reflect"
	"testing"
)

// A model with no declared inputs takes text and image (#141).
func TestValidateDefaultsInputsToTextAndImage(t *testing.T) {
	cfg := Config{Server: ServerConfig{Host: "127.0.0.1", Port: 24180}, Providers: []ProviderConfig{{
		ID: "p", Enabled: true, API: "openai-compatible", AuthType: "none", BaseURL: "https://api.example.test/v1",
		Models: []ModelConfig{{ID: "unknown"}, {ID: "textonly", Inputs: []string{"text"}}},
	}}}
	if err := ValidateConfig(&cfg); err != nil {
		t.Fatal(err)
	}
	models := cfg.Providers[0].Models
	if want := []string{"text", "image"}; !reflect.DeepEqual(models[0].Inputs, want) {
		t.Errorf("undeclared inputs = %v, want %v", models[0].Inputs, want)
	}
	if want := []string{"text"}; !reflect.DeepEqual(models[1].Inputs, want) {
		t.Errorf("declared inputs = %v, want %v", models[1].Inputs, want)
	}
}
