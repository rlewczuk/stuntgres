package tsdict

import (
	"context"
	"fmt"
	"slices"
	"sync"

	"stuntgres/internal/fts"
	"stuntgres/internal/sqltype/unicode16"
)

// Language providers are immutable implementation identities, not user labels.
// A later language adds a real kernel and one entry in this table. A seed
// language is installed at engine start as <name>_stem and the <name>
// configuration, in table order; stopwords says whether its seed dictionary
// uses the released <name>.stop list.
type snowballLanguage struct {
	name            string
	stem            func(string) string
	seed, stopwords bool
}

var snowballLanguages = [...]snowballLanguage{
	{name: "english", stem: englishStem, seed: true, stopwords: true},
	{name: "arabic", stem: arabicStem, seed: true},
	{name: "armenian", stem: armenianStem, seed: true},
	{name: "basque", stem: basqueStem, seed: true},
	{name: "danish", stem: danishStem, seed: true, stopwords: true},
	{name: "dutch", stem: dutchStem, seed: true, stopwords: true},
	{name: "estonian", stem: estonianStem, seed: true},
	{name: "german", stem: germanStem, seed: true, stopwords: true},
	{name: "greek", stem: greekStem, seed: true},
	{name: "hindi", stem: hindiStem, seed: true},
	{name: "hungarian", stem: hungarianStem, seed: true, stopwords: true},
	{name: "irish", stem: irishStem, seed: true},
	{name: "italian", stem: italianStem, seed: true, stopwords: true},
	{name: "lithuanian", stem: lithuanianStem, seed: true},
	{name: "norwegian", stem: norwegianStem, seed: true, stopwords: true},
	{name: "portuguese", stem: portugueseStem, seed: true, stopwords: true},
	{name: "yiddish", stem: yiddishStem, seed: true},
	{name: "indonesian", stem: indonesianStem, seed: true},
	{name: "nepali", stem: nepaliStem, seed: true, stopwords: true},
	{name: "porter", stem: porterStem},
	{name: "romanian", stem: romanianStem, seed: true},
	{name: "spanish", stem: spanishStem, seed: true, stopwords: true},
	{name: "swedish", stem: swedishStem, seed: true, stopwords: true},
	{name: "tamil", stem: tamilStem, seed: true},
	{name: "turkish", stem: turkishStem, seed: true, stopwords: true},
	{name: "serbian", stem: serbianStem, seed: true},
	{name: "finnish", stem: finnishStem, seed: true, stopwords: true},
	{name: "catalan", stem: catalanStem, seed: true},
	{name: "french", stem: frenchStem, seed: true, stopwords: true},
	{name: "russian", stem: russianStem, seed: true, stopwords: true},
}

// SeedSnowball is one seed Snowball dictionary.
type SeedSnowball struct {
	Language   string
	Stopwords  bool
	Dictionary *SnowballDictionary
}

// SeedSnowballDictionaries compiles the seed dictionaries once, in table
// order, and shares the immutable result; callers never modify it.
var SeedSnowballDictionaries = sync.OnceValues(func() ([]SeedSnowball, error) {
	seeds := make([]SeedSnowball, 0, len(snowballLanguages))
	for _, l := range snowballLanguages {
		if !l.seed {
			continue
		}
		stopwords := ""
		if l.stopwords {
			stopwords = l.name
		}
		d, err := CompileSnowballDictionary(context.Background(), l.name, stopwords)
		if err != nil {
			return nil, err
		}
		seeds = append(seeds, SeedSnowball{Language: l.name, Stopwords: l.stopwords, Dictionary: d})
	}
	return seeds, nil
})

func lookupSnowballLanguage(name string) *snowballLanguage {
	for i := range snowballLanguages {
		p := &snowballLanguages[i]
		if len(name) != len(p.name) {
			continue
		}
		same := true
		for j := range len(name) {
			c := name[j]
			if c >= 'A' && c <= 'Z' {
				c += 'a' - 'A'
			}
			if c != p.name[j] {
				same = false
				break
			}
		}
		if same {
			return p
		}
	}
	return nil
}

// SnowballDictionary owns immutable configured spelling and registered authority.
type SnowballDictionary struct {
	provider            *snowballLanguage
	language, stopwords string
	words               []string
}

func CheckSnowballLanguage(language string) error {
	if lookupSnowballLanguage(language) == nil {
		return DictionaryError("42704", fmt.Sprintf(`no Snowball stemmer available for language "%s" and encoding "UTF8"`, language))
	}
	return nil
}

func CompileSnowballDictionary(ctx context.Context, language, stopwords string) (*SnowballDictionary, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if err := CheckSnowballLanguage(language); err != nil {
		return nil, err
	}
	words, err := loadDictionaryStopwords(ctx, stopwords)
	if err != nil {
		return nil, err
	}
	return &SnowballDictionary{provider: lookupSnowballLanguage(language), language: language, stopwords: stopwords, words: words}, nil
}

func (d *SnowballDictionary) Configured(language, stopwords string) bool {
	return d != nil && d.provider != nil && d.provider == lookupSnowballLanguage(language) && d.language == language && d.stopwords == stopwords
}

func (*SnowballDictionary) Filtering() bool { return false }

func (d *SnowballDictionary) Lexize(ctx context.Context, input string) (fts.LexicalResult, error) {
	token, err := unicode16.ConvertCase(ctx, input, unicode16.Lower, unicode16.ASCII)
	if err != nil {
		return fts.LexicalResult{}, err
	}
	// The release guard uses original input bytes before lookup and stemming.
	if len(input) > 1000 {
		return fts.LexicalResult{Recognized: true, Lexemes: []fts.Lexeme{{Text: token}}}, ctx.Err()
	}
	_, stopped := slices.BinarySearch(d.words, token)
	if token == "" || stopped {
		return fts.LexicalResult{Recognized: true}, ctx.Err()
	}
	stem := d.provider.stem(token)
	if stem == "" {
		stem = token
	}
	return fts.LexicalResult{Recognized: true, Lexemes: []fts.Lexeme{{Text: stem}}}, ctx.Err()
}
