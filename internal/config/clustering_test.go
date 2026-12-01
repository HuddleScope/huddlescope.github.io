package config

import (
	"os"
	"path/filepath"
	"testing"
	"time"
)

func writeClustering(t *testing.T, body string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "clustering.yaml")
	if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
	return path
}

// TestParseClustering (#268): conf/clustering.yaml tunes the clusterer; a
// missing file keeps the pre-#268 clusterer, invalid values are errors.
func TestParseClustering(t *testing.T) {
	path := writeClustering(t, "similarity_threshold: 0.4\nstem: true\nbigram_weight: 0.2\nperson_boost: 0.1\ntime_decay_half_life: 12h\ntitle_stopwords: [the, nfl]\n")
	c := Config{ClusteringFile: path, SimilarityThreshold: 0.5}
	if err := c.parseClustering(); err != nil {
		t.Fatalf("parseClustering: %v", err)
	}
	if c.SimilarityThreshold != 0.4 {
		t.Errorf("SimilarityThreshold = %v; want 0.4 from the file", c.SimilarityThreshold)
	}
	want := ClusteringTuning{TitleStopwords: []string{"the", "nfl"}, Stem: true, BigramWeight: 0.2, PersonBoost: 0.1, TimeDecayHalfLife: 12 * time.Hour}
	if c.Clustering.Stem != want.Stem || c.Clustering.BigramWeight != want.BigramWeight || c.Clustering.PersonBoost != want.PersonBoost ||
		c.Clustering.TimeDecayHalfLife != want.TimeDecayHalfLife || len(c.Clustering.TitleStopwords) != 2 {
		t.Errorf("Clustering = %+v; want %+v", c.Clustering, want)
	}

	missing := Config{ClusteringFile: filepath.Join(t.TempDir(), "missing.yaml"), SimilarityThreshold: 0.5}
	if err := missing.parseClustering(); err != nil {
		t.Errorf("a missing clustering file must be allowed: %v", err)
	}
	if missing.SimilarityThreshold != 0.5 || missing.Clustering.Stem || missing.Clustering.TitleStopwords != nil {
		t.Errorf("a missing file must keep the pre-#268 settings: %+v", missing)
	}

	for name, body := range map[string]string{
		"malformed":      "stem: [unclosed",
		"threshold zero": "similarity_threshold: 0\n",
		"threshold > 1":  "similarity_threshold: 1.5\n",
		"bigram > 1":     "bigram_weight: 2\n",
		"negative boost": "person_boost: -0.1\n",
		"bad half-life":  "time_decay_half_life: soon\n",
		"neg half-life":  "time_decay_half_life: -1h\n",
	} {
		if err := (&Config{ClusteringFile: writeClustering(t, body)}).parseClustering(); err == nil {
			t.Errorf("%s: expected an error", name)
		}
	}
}

// TestParseClustering_ExplicitThresholdWins (#268): HSC_SIMILARITY_THRESHOLD
// set in the environment or the --config file beats the YAML value.
func TestParseClustering_ExplicitThresholdWins(t *testing.T) {
	path := writeClustering(t, "similarity_threshold: 0.35\n")
	t.Setenv("HSC_CLUSTERING_FILE", path)
	t.Setenv("HSC_SIMILARITY_THRESHOLD", "0.6")
	var c Config
	c.loadFromEnv()
	if c.ClusteringFile != path {
		t.Fatalf("HSC_CLUSTERING_FILE not read: %q", c.ClusteringFile)
	}
	if err := c.parseClustering(); err != nil {
		t.Fatal(err)
	}
	if c.SimilarityThreshold != 0.6 {
		t.Errorf("SimilarityThreshold = %v; want the explicit 0.6", c.SimilarityThreshold)
	}

	envFile := filepath.Join(t.TempDir(), "hsc.env")
	if err := os.WriteFile(envFile, []byte("HSC_SIMILARITY_THRESHOLD=0.55\nHSC_CLUSTERING_FILE="+path+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	var f Config
	if err := loadEnvFile(envFile, &f); err != nil {
		t.Fatal(err)
	}
	if err := f.parseClustering(); err != nil {
		t.Fatal(err)
	}
	if f.SimilarityThreshold != 0.55 || f.ClusteringFile != path {
		t.Errorf("--config file: threshold=%v file=%q; want 0.55 and %q", f.SimilarityThreshold, f.ClusteringFile, path)
	}
}

// TestRepoClusteringFile (#268): the committed conf/clustering.yaml is valid
// and enables the measured tuning.
func TestRepoClusteringFile(t *testing.T) {
	c := Config{ClusteringFile: filepath.Join("..", "..", "conf", "clustering.yaml"), SimilarityThreshold: defaultSimilarityThreshold}
	if err := c.parseClustering(); err != nil {
		t.Fatalf("conf/clustering.yaml: %v", err)
	}
	if !c.Clustering.Stem || c.Clustering.BigramWeight <= 0 || c.Clustering.PersonBoost <= 0 || c.Clustering.TimeDecayHalfLife <= 0 {
		t.Errorf("committed tuning not enabled: %+v", c.Clustering)
	}
	if len(c.Clustering.TitleStopwords) == 0 {
		t.Error("committed tuning has no title stopwords")
	}
}

// TestClustererSettings_AppliesTuning (#268): the clusterer built from the
// config carries the YAML tuning; zero tuning leaves the knobs off.
func TestClustererSettings_AppliesTuning(t *testing.T) {
	c := validConfigForClustering()
	c.Clustering = ClusteringTuning{TitleStopwords: []string{"the"}, Stem: true, BigramWeight: 0.3, PersonBoost: 0.3, TimeDecayHalfLife: 24 * time.Hour}
	cl := c.ClustererSettings()
	if cl.Tokenizer == nil || cl.BigramWeight != 0.3 || cl.PersonBoost != 0.3 || cl.TimeDecayHalfLife != 24*time.Hour {
		t.Errorf("tuning not applied: %+v", cl)
	}
	plain := validConfigForClustering().ClustererSettings()
	if plain.Tokenizer != nil || plain.BigramWeight != 0 || plain.PersonBoost != 0 || plain.TimeDecayHalfLife != 0 {
		t.Errorf("zero tuning must leave the clusterer untouched: %+v", plain)
	}
}

func validConfigForClustering() Config {
	return Config{
		SimilarityThreshold: 0.35,
		TemporalWindow:      48 * time.Hour,
		HeartbeatFile:       "h.json",
		FeedsFile:           "f.json",
		DataDir:             "data",
		HugoContentDir:      "content",
		DataFile:            "homepage.json",
		RequestTimeout:      time.Second,
		UserAgent:           "test",
	}
}
