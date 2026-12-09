package design

import "testing"

func TestPolishTextRemovesMarkdownAndPlaceholderName(t *testing.T) {
	cases := []struct{ lang, in, want string }{
		{"it", "Una prova di **1 month** con **Untitled design project** ogni giorno.", "Una prova di 1 month con il progetto ogni giorno."},
		{"it", "Untitled design project aiuta. Untitled Design Project resta.", "Il progetto aiuta. Il progetto resta."},
		{"en", "We test __Untitled design project__ daily.", "We test the project daily."},
		{"en", "Nothing to change here.", "Nothing to change here."},
	}
	for _, c := range cases {
		if got := polishText(c.lang, c.in); got != c.want {
			t.Errorf("polishText(%q) = %q, want %q", c.in, got, c.want)
		}
	}
}

func TestPolishDocumentKeepsTheTitle(t *testing.T) {
	doc := &EvalReportDoc{Title: "Untitled design project", Subtitle: "Valuta **Untitled design project**", Context: []string{"Untitled design project è una app."}}
	polishDocument(doc, "it")
	if doc.Title != "Untitled design project" || doc.Subtitle != "Valuta il progetto" || doc.Context[0] != "Il progetto è una app." {
		t.Errorf("got %q / %q / %q", doc.Title, doc.Subtitle, doc.Context)
	}
}

func TestMergeDropsTheSameTextWrittenForEveryGoal(t *testing.T) {
	doc := &EvalReportDoc{Goals: []EvalGoal{{ID: "G1", Name: "Competence", Meaning: "catalogue one"}, {ID: "G2", Name: "Relatedness", Meaning: "catalogue two"}}}
	same := "Interpreta la frase appena scritta dal giocatore"
	first := evalContextAnswer{Goals: []evalGoalText{{ID: "G1", Meaning: same, WhyHere: same}, {ID: "G2", Meaning: same, WhyHere: same}}}
	if explained := mergeEvaluationTexts(doc, nil, first, evalMethodsAnswer{}); explained != 0 {
		t.Errorf("explained = %d, want 0", explained)
	}
	if doc.Goals[0].Meaning != "catalogue one" || doc.Goals[1].WhyHere != "" {
		t.Errorf("goals = %+v", doc.Goals)
	}
}

func TestTidyDropsAssumptionsAboutTheProjectName(t *testing.T) {
	doc := &ReportDoc{Assumptions: []string{"Il nome del progetto è proposto in questo rapporto.", "Le classi pilota sono disponibili da marzo."}}
	tidyDocument(doc)
	if len(doc.Assumptions) != 1 || doc.Assumptions[0] != "Le classi pilota sono disponibili da marzo." {
		t.Errorf("assumptions = %q", doc.Assumptions)
	}
}
