package design

import (
	"context"
	"fmt"
	"reflect"
	"regexp"
	"strings"
	"time"
	"unicode"

	"github.com/gamidoc/backend/internal/ai"
)

// The fixed texts of the documents (titles, headings, labels) follow the language of the
// design: English by default, Italian when the Spark is in Italian. The texts written by
// the AI are already in that language; these keep the page from mixing two languages.

// docLanguageCode is "it" for a design written in Italian, "en" otherwise.
func docLanguageCode(status Status) string {
	if strings.HasPrefix(strings.ToLower(documentLanguage(status)), "ital") {
		return "it"
	}
	return "en"
}

// italianText translates the fixed English texts of the documents. A text without an
// entry stays in English.
var italianText = map[string]string{
	// Document types and notes
	"Design report":                     "Design report",
	"Game Design Document":              "Game Design Document",
	"UX evaluation report":              "Report della valutazione UX",
	"UX evaluation plan":                "Piano di valutazione UX",
	"Design document":                   "Documento di design",
	"Contents":                          "Indice",
	aiNote:                              "Scritto con l'AI a partire dai dati inseriti nel Design System di GamiDoc. Rileggilo prima di usarlo.",
	plainNote:                           "Generato dai dati inseriti nel Design System di GamiDoc (senza spiegazioni dell'AI).",
	evaluationAINote:                    "Scritto con l'AI a partire dalla valutazione UX e dal design inseriti in GamiDoc. Rileggilo prima di usarlo.",
	evaluationPlainNote:                 "Costruito dalla valutazione UX inserita in GamiDoc: ogni scelta con la sua descrizione dal catalogo di GamiDoc.",
	"Check every reference before use.": "Verifica ogni riferimento prima di usarlo.",

	// Design report
	"The design at a glance":       "Il design in sintesi",
	"Who it is for":                "Per chi è",
	"What we want them to do":      "Cosa vogliamo che facciano",
	"What motivates them":          "Cosa li motiva",
	"How we will know it works":    "Come sapremo che funziona",
	"The main risk":                "Il rischio principale",
	"How we address it":            "Come lo affrontiamo",
	"CORE LOOP":                    "CICLO PRINCIPALE",
	"LONG LOOP":                    "CICLO LUNGO",
	"In short.":                    "In breve.",
	"Why":                          "Perché",
	"What it means":                "Cosa significa",
	"In the design":                "Nel design",
	"Watch out.":                   "Attenzione.",
	"When":                         "Quando",
	"Type":                         "Tipo",
	"Channel":                      "Canale",
	"Game element":                 "Elemento di gioco",
	"Why this way.":                "Perché così.",
	"Technical.":                   "Aspetti tecnici.",
	"How the choices fit together": "Come le scelte stanno insieme",
	"Where the choices in different sections support each other, where they may conflict, and what is left uncovered.": "Dove le scelte delle diverse sezioni si sostengono, dove possono entrare in conflitto e cosa resta scoperto.",
	"Outcome":                "Esito",
	"Reinforce each other":   "Si rafforzano a vicenda",
	"Keep an eye on":         "Da tenere d'occhio",
	"Not covered":            "Non coperto",
	"Choices involved":       "Scelte coinvolte",
	"How it is handled":      "Come viene gestito",
	"Link to the evaluation": "Collegamento con la valutazione",
	"Design choice":          "Scelta di design",
	"Evaluation goal":        "Obiettivo della valutazione",
	"How it is measured":     "Come si misura",
	"Assumptions":            "Ipotesi di lavoro",
	"Glossary":               "Glossario",
	"The terms used in GamiDoc and what they mean. Definitions come from the Design System catalogue.": "I termini usati in GamiDoc e il loro significato. Le definizioni vengono dal catalogo del Design System.",
	"Term in GamiDoc": "Termine in GamiDoc",
	"Meaning":         "Significato",
	"References":      "Bibliografia",

	// Design sections
	"Context":                 "Contesto",
	"Experience over time":    "L'esperienza nel tempo",
	"Personalisation":         "Personalizzazione",
	"The game":                "Il gioco",
	"Feedback and evaluation": "Feedback e valutazione",
	"Technical requirements":  "Requisiti tecnici",

	// Game Design Document
	"Design on one page":   "Il design in una pagina",
	"High concept.":        "Idea in breve.",
	"Domain":               "Ambito",
	"Players":              "Giocatori",
	"Target behaviour":     "Comportamento da incoraggiare",
	"Modality":             "Modalità",
	"Design pillars":       "Pilastri del design",
	"Out of scope for v1:": "Escluso dalla prima versione:",
	"Aspect":               "Aspetto",
	"Description":          "Descrizione",
	"Player types (Hexad) and what serves them": "Tipi di giocatore (Hexad) e cosa li serve",
	"Motivated by":                  "Motivato da",
	"Served by":                     "Servito da",
	"Core gameplay":                 "Gameplay di base",
	"Loop":                          "Ciclo",
	"Steps":                         "Passi",
	"Frequency":                     "Frequenza",
	"Global rules":                  "Regole generali",
	"Game systems":                  "Sistemi di gioco",
	"Purpose.":                      "Scopo.",
	"Rules":                         "Regole",
	"Values":                        "Valori",
	"Parameter":                     "Parametro",
	"Value":                         "Valore",
	"Feedback":                      "Feedback",
	"Risks and safeguards":          "Rischi e tutele",
	"From GamiDoc:":                 "Dai dati di GamiDoc:",
	"Progression and rewards":       "Progressione e ricompense",
	"Reward":                        "Ricompensa",
	"Where it appears":              "Dove compare",
	"Player journey":                "Percorso del giocatore",
	"Moment":                        "Momento",
	"What the player does":          "Cosa fa il giocatore",
	"What the system does":          "Cosa fa il sistema",
	"Risk to watch":                 "Rischio da tenere d'occhio",
	"Adaptation rules":              "Regole di adattamento",
	"If…":                           "Se…",
	"Then the system…":              "Allora il sistema…",
	"Player control":                "Controllo del giocatore",
	"Feedback and screens":          "Feedback e schermate",
	"ID":                            "ID",
	"Example message":               "Messaggio di esempio",
	"Channel and timing":            "Canale e tempi",
	"System":                        "Sistema",
	"Area":                          "Area",
	"Requirement":                   "Requisito",
	"Risks":                         "Rischi",
	"Risk":                          "Rischio",
	"Mitigation":                    "Mitigazione",
	"Systems":                       "Sistemi",
	"Success metrics":               "Metriche di successo",
	"Metric":                        "Metrica",
	"Target":                        "Obiettivo",
	"Appendix A · Design rationale": "Appendice A · Motivazioni del design",
	"Why the main choices were made. Numbers in brackets refer to the references in Appendix B.": "Perché sono state fatte le scelte principali. I numeri tra parentesi rimandano alla bibliografia dell'Appendice B.",
	"Appendix B · Glossary and references":                                                       "Appendice B · Glossario e bibliografia",
	"Term":                                                                                       "Termine",

	// UX evaluation report
	"The project and what we want to find out":            "Il progetto e cosa vogliamo scoprire",
	"The goals and what they mean":                        "Gli obiettivi e cosa significano",
	"Questions, hypotheses and the reasoning behind them": "Domande, ipotesi e il ragionamento dietro",
	"The methods, explained":                              "I metodi, spiegati",
	"The instruments, explained":                          "Gli strumenti, spiegati",
	"How the choices complement each other":               "Come le scelte si completano",
	"Next steps":                                          "Prossimi passi",
	"How it is organised.":                                "Come è organizzato.",
	"Every goal, method and instrument is explained with the same outline: what it is, why it was chosen for this project, what it measures, how to read the results, its limits and its sources. Ids such as G1, RQ1, H1, M1 and I1 link the parts; numbers in square brackets refer to the references at the end.": "Ogni obiettivo, metodo e strumento è spiegato con lo stesso schema: cos'è, perché è stato scelto per questo progetto, cosa misura, come leggere i risultati, i limiti e le fonti. Le sigle collegano le parti: G sono gli obiettivi, RQ le domande di ricerca, H le ipotesi, M i metodi e I gli strumenti; i numeri tra parentesi quadre rimandano alla bibliografia in fondo.",
	"Why here":                    "Perché qui",
	"Exploratory · no hypothesis": "Esplorativa · senza ipotesi",
	"Goals:":                      "Obiettivi:",
	"What it is":                  "Cos'è",
	"Limits.":                     "Limiti.",
	"Method:":                     "Metodo:",
	"Covers:":                     "Copre:",
	"In part:":                    "In parte:",
	"Why in this project":         "Perché in questo progetto",
	"What it measures":            "Cosa misura",
	"How to read the results":     "Come leggere i risultati",
	"Plan ID":                     "ID del piano",
	"Date":                        "Data",
	"Development stage":           "Fase di sviluppo",
	"Participants":                "Partecipanti",
	"Study duration":              "Durata dello studio",
	"Scope":                       "Ampiezza",

	// Values of the evaluation set-up on the cover.
	"Concept / idea":          "Idea / concept",
	"Low-fidelity prototype":  "Prototipo a bassa fedeltà",
	"High-fidelity prototype": "Prototipo ad alta fedeltà",
	"Deployed system":         "Sistema in uso",
	"1 week":                  "1 settimana",
	"1-2 weeks":               "1-2 settimane",
	"1 month":                 "1 mese",
	"3+ months":               "3 mesi o più",

	// Reward types (GDD rewards table).
	"Power reward":       "Potenziamento",
	"Utility reward":     "Utilità",
	"Content access":     "Accesso a contenuti",
	"Information reward": "Informazione",
	"Narrative reward":   "Narrativa",
	"Cosmetic reward":    "Estetica",
	"Cosmetic":           "Estetica",
	"Resource reward":    "Risorse",
	"Real-world":         "Mondo reale",
}

// translateText returns the text in the document language (English when there is no
// translation).
func translateText(lang, text string) string {
	if lang == "it" {
		if translated, ok := italianText[text]; ok {
			return translated
		}
	}
	return text
}

var italianMonths = [...]string{"gennaio", "febbraio", "marzo", "aprile", "maggio", "giugno", "luglio",
	"agosto", "settembre", "ottobre", "novembre", "dicembre"}

// formatDocDate writes the date of the document in its language.
func formatDocDate(lang string, t time.Time) string {
	if lang == "it" {
		return fmt.Sprintf("%d %s %d", t.Day(), italianMonths[t.Month()-1], t.Year())
	}
	return t.Format("2 January 2006")
}

// scopeText is the "Scope" cover fact of the evaluation report.
func scopeText(lang string, goals, methods, instruments int) string {
	if lang == "it" {
		return fmt.Sprintf("%d obiettivi · %d metodi · %d strumenti", goals, methods, instruments)
	}
	return fmt.Sprintf("%d goals · %d methods · %d instruments", goals, methods, instruments)
}

// mechanicSource writes a GamiDoc field name the way the designer saw it:
// "Objectives mechanics 1" becomes "Objectives 1", "Points mechanics 1 and 2" "Points 1 and 2".
var mechanicSource = regexp.MustCompile(`\b([A-Z][a-z]+(?: [a-z]+)?) mechanics\b`)

func readableSource(text string) string {
	return mechanicSource.ReplaceAllString(text, "$1")
}

// GlossaryTranslation holds the glossary of a document in its language: the group titles
// (by field key) and the meanings (by term). Terms keep their GamiDoc name.
type GlossaryTranslation struct {
	Titles   map[string]string
	Meanings map[string]string
}

func glossaryTranslations(document any) *GlossaryTranslation {
	switch doc := document.(type) {
	case *ReportDoc:
		return doc.GlossaryText
	case *GDDDoc:
		return doc.GlossaryText
	}
	return nil
}

// translateGlossary applies the translated titles and meanings, keeping the catalogue text
// where a translation is missing.
func translateGlossary(groups []GlossaryGroup, tr *GlossaryTranslation) []GlossaryGroup {
	if tr == nil {
		return groups
	}
	for i := range groups {
		if title := strings.TrimSpace(tr.Titles[groups[i].Title]); title != "" {
			groups[i].Title = title
		}
		for j := range groups[i].Terms {
			if meaning := strings.TrimSpace(tr.Meanings[groups[i].Terms[j].Term]); meaning != "" {
				groups[i].Terms[j].Meaning = meaning
			}
		}
	}
	return groups
}

var bareFeedbackID = regexp.MustCompile(`^F\d+$`)

// readableGDDLinks makes the cross references of a GDD readable on their own: a feedback
// listed by id gets its moment ("F1 · Dopo una risposta corretta") and the GamiDoc sources
// use the names the designer saw ("Points 2", not "Points mechanics 2").
func readableGDDLinks(doc *GDDDoc) {
	moments := map[string]string{}
	for _, feedback := range doc.Feedback {
		if moment := strings.TrimSpace(feedback.Moment); moment != "" {
			moments[strings.TrimSpace(feedback.ID)] = moment
		}
	}
	for i := range doc.Systems {
		for j, item := range doc.Systems[i].Feedback {
			id := strings.TrimSpace(item)
			if moment, ok := moments[id]; ok && bareFeedbackID.MatchString(id) {
				doc.Systems[i].Feedback[j] = id + " · " + moment
			}
		}
		doc.Systems[i].FromGamiDoc = readableSource(doc.Systems[i].FromGamiDoc)
	}
}

// readableEvaluationLinks writes the goals and methods next to their ids ("G3 · Behavioral
// Impact") in the method and instrument cards.
func readableEvaluationLinks(doc *EvalReportDoc) {
	names := map[string]string{}
	for _, goal := range doc.Goals {
		names[goal.ID] = goal.Name
	}
	for _, method := range doc.Methods {
		names[method.ID] = method.Name
	}
	named := func(ids []string) []string {
		out := make([]string, len(ids))
		for i, id := range ids {
			id = strings.TrimSpace(id)
			if name, ok := names[id]; ok && name != "" && !strings.Contains(id, "·") {
				out[i] = id + " · " + name
			} else {
				out[i] = id
			}
		}
		return out
	}
	for i := range doc.Methods {
		doc.Methods[i].Goals = named(doc.Methods[i].Goals)
	}
	for i := range doc.Instrs {
		doc.Instrs[i].Methods = named(doc.Instrs[i].Methods)
		doc.Instrs[i].Covers = named(doc.Instrs[i].Covers)
		doc.Instrs[i].Partial = named(doc.Instrs[i].Partial)
	}
}

// clarityRules are added to the prompts of every document: the reader did not take part in
// the design and may not know game-design or research jargon.
const clarityRules = `Clarity — the reader did not take part in the design and may not know game-design or research jargon:
- One idea per sentence; sentences of about 25 words at most. Prefer a short list to a long sentence full of brackets and slashes.
- Write the whole text in the language of the document. Do not drop English words into it when the language has a common word ("carburante", not "fuel"; "serie", not "streak"; "suggerimento", not "hint"; "esercizio gemello", not "twin exercise"). Option and catalog names (e.g. "Achiever", "Competence / Mastery", "Diary Study") stay as they are, but inside a sentence say what they mean or use them as names, with the right article and gender.
- Explain a technical term the first time you use it, in a few plain words, or replace it with plain words (e.g. "an exercise with the same structure and different numbers" rather than "isomorphic item"; "the share of skipped exercises" rather than "skip rate").
- Write numbers and ranges plainly ("tra il 70 e l'80%", "3, 5 o 8 esercizi") rather than symbols like "~70–80%" or "3/5/8".
- Never use a placeholder name such as "Untitled design project" or "Your project" as the name of the system: call it "the project" (in Italian "il progetto").
- Check spelling and agreement before answering.`

// isPlaceholderTitle reports whether a title is a default name rather than a real one.
func isPlaceholderTitle(title string) bool {
	switch strings.ToLower(strings.TrimSpace(title)) {
	case "", "untitled design project", "untitled project", "untitled", "your project", "new project",
		"progetto senza titolo", "nuovo progetto", "il tuo progetto":
		return true
	}
	return false
}

// translateGlossaryWithAI translates the glossary (group titles and meanings; the terms keep
// their GamiDoc name) into the language of the design, in one request. It returns nil when
// the design is in English or the request fails: the glossary then stays in English.
func translateGlossaryWithAI(ctx context.Context, assistant ai.Assistant, status Status) *GlossaryTranslation {
	language := documentLanguage(status)
	if language == "" || strings.HasPrefix(strings.ToLower(language), "engl") {
		return nil
	}
	groups := buildGlossary(status)
	if len(groups) == 0 {
		return nil
	}
	var keys []schemaKey
	var b strings.Builder
	fmt.Fprintf(&b, "Translate this glossary of a gamification design into %s. Keep the meaning exact, in plain words, one or two sentences each. Answer each key with the translation only.\n\n", language)
	titleKeys := map[string]string{}
	meaningKeys := map[string]string{}
	n := 0
	for _, group := range groups {
		n++
		key := fmt.Sprintf("title_%d", n)
		titleKeys[key] = group.Title
		keys = append(keys, schemaKey{key, jsonSchema{"type": "string", "description": "the heading \"" + group.Title + "\" translated"}})
		fmt.Fprintf(&b, "%s (heading): %s\n", key, group.Title)
		for _, term := range group.Terms {
			n++
			key := fmt.Sprintf("meaning_%d", n)
			meaningKeys[key] = term.Term
			keys = append(keys, schemaKey{key, jsonSchema{"type": "string", "description": "the meaning of \"" + term.Term + "\" translated"}})
			fmt.Fprintf(&b, "%s (meaning of \"%s\"): %s\n", key, term.Term, term.Meaning)
		}
	}
	raw, err := askByKeys(ctx, assistant, "glossary_translation", "You translate the glossary of a design document faithfully and clearly.", b.String(), keys)
	if err != nil {
		return nil
	}
	tr := &GlossaryTranslation{Titles: map[string]string{}, Meanings: map[string]string{}}
	for key, title := range titleKeys {
		if text := strings.TrimSpace(rawString(raw[key])); text != "" {
			tr.Titles[title] = text
		}
	}
	for key, term := range meaningKeys {
		if text := strings.TrimSpace(rawString(raw[key])); usable(text) || len(strings.Fields(text)) >= 2 {
			tr.Meanings[term] = text
		}
	}
	return tr
}

// setGlossaryText attaches the translated glossary to a report or a GDD.
func setGlossaryText(document any, tr *GlossaryTranslation) {
	switch doc := document.(type) {
	case *ReportDoc:
		doc.GlossaryText = tr
	case *GDDDoc:
		doc.GlossaryText = tr
	}
}

// placeholderName matches a default project name written inside a sentence (the stored
// design text or the model may use it as if it were the name of the system).
var placeholderName = regexp.MustCompile(`(?i)\buntitled design project\b|\buntitled project\b|\bprogetto senza titolo\b`)

// markdownBold matches **text** / __text__: the documents are not markdown, the stars
// would be printed as they are.
var markdownBold = regexp.MustCompile(`\*\*([^*]+)\*\*|__([^_]+)__`)

// polishText removes markdown bold and replaces a placeholder project name with "il
// progetto" / "the project" (capitalised at the start of a sentence).
func polishText(lang, text string) string {
	if !strings.Contains(text, "**") && !strings.Contains(text, "__") && !placeholderName.MatchString(text) {
		return text
	}
	text = markdownBold.ReplaceAllString(text, "$1$2")
	text = strings.ReplaceAll(text, "**", "")
	name := "the project"
	if lang == "it" {
		name = "il progetto"
	}
	for {
		loc := placeholderName.FindStringIndex(text)
		if loc == nil {
			break
		}
		replacement := name
		before := strings.TrimRightFunc(text[:loc[0]], unicode.IsSpace)
		if before == "" || strings.HasSuffix(before, ".") || strings.HasSuffix(before, "!") || strings.HasSuffix(before, "?") || strings.HasSuffix(before, ":") {
			replacement = strings.ToUpper(name[:1]) + name[1:]
		}
		text = text[:loc[0]] + replacement + text[loc[1]:]
	}
	return text
}

// polishDocument applies polishText to every text of the document except its title (the
// cover shows the name of the design as set by the user).
func polishDocument(document any, lang string) {
	value := reflect.ValueOf(document)
	if value.Kind() != reflect.Pointer || value.IsNil() {
		return
	}
	polishValue(value.Elem(), lang, true)
}

func polishValue(value reflect.Value, lang string, top bool) {
	switch value.Kind() {
	case reflect.Pointer:
		if !value.IsNil() {
			polishValue(value.Elem(), lang, false)
		}
	case reflect.String:
		if value.CanSet() {
			value.SetString(polishText(lang, value.String()))
		}
	case reflect.Slice, reflect.Array:
		for i := 0; i < value.Len(); i++ {
			polishValue(value.Index(i), lang, false)
		}
	case reflect.Struct:
		for i := 0; i < value.NumField(); i++ {
			if !value.Type().Field(i).IsExported() || (top && value.Type().Field(i).Name == "Title") {
				continue
			}
			polishValue(value.Field(i), lang, false)
		}
	}
}
