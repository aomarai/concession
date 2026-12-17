package watchlist

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/aomarai/concession/internal/domain"
	"github.com/aomarai/concession/internal/testutil"
	"github.com/google/uuid"
)

func TestExportReturnsOnlyOwnListsWithItemsInOrder(t *testing.T) {
	e := newEnv(t)
	listID := e.newList(t, domain.WatchlistTypeMovie)
	if _, err := e.svc.AddItem(context.Background(), e.owner, listID, 603, "first"); err != nil {
		t.Fatal(err)
	}
	e.addMovies(t, listID, 497)

	// A list someone else owns is not the caller's to export, even as a member.
	outsider := uuid.New()
	theirs := domain.Watchlist{OwnerID: outsider, Title: "Theirs", Privacy: domain.PrivacyPrivate, Type: domain.WatchlistTypeShow}
	if err := e.db.Create(&theirs).Error; err != nil {
		t.Fatal(err)
	}
	if err := e.db.Create(&domain.Collaborator{UserID: e.owner, WatchlistID: theirs.ID, Role: domain.RoleEditor}).Error; err != nil {
		t.Fatal(err)
	}

	exp, err := e.svc.Export(context.Background(), e.owner)
	if err != nil {
		t.Fatal(err)
	}
	if exp.Version != ExportVersion || len(exp.Watchlists) != 1 {
		t.Fatalf("export = %+v", exp)
	}
	got := exp.Watchlists[0]
	if got.Title != "List" || got.Type != domain.WatchlistTypeMovie || len(got.Items) != 2 {
		t.Fatalf("list = %+v", got)
	}
	if got.Items[0].TMDBID != 603 || got.Items[0].Notes != "first" || got.Items[1].TMDBID != 497 || got.Items[1].Notes != "" {
		t.Errorf("items = %+v", got.Items)
	}
}

func TestExportWithoutListsIsEmpty(t *testing.T) {
	e := newEnv(t)
	exp, err := e.svc.Export(context.Background(), e.owner)
	if err != nil {
		t.Fatal(err)
	}
	if exp.Version != ExportVersion || len(exp.Watchlists) != 0 {
		t.Errorf("export = %+v", exp)
	}
}

func TestExportSkipsTitlesThatAreGone(t *testing.T) {
	e := newEnv(t)
	movList := e.newList(t, domain.WatchlistTypeMovie)
	e.addMovies(t, movList, 603)
	var movie domain.Movie
	if err := e.db.Where("tmdb_id = ?", 603).First(&movie).Error; err != nil {
		t.Fatal(err)
	}
	if err := e.db.Delete(&movie).Error; err != nil { // soft delete: the item's movie relation goes away
		t.Fatal(err)
	}

	showList := e.newList(t, domain.WatchlistTypeShow)
	nameless := domain.Show{Name: "No TMDB ID"}
	if err := e.db.Create(&nameless).Error; err != nil {
		t.Fatal(err)
	}
	item := domain.WatchlistItem{WatchlistID: showList, ItemType: domain.WatchlistTypeShow, AddedByID: e.owner, ShowID: &nameless.ID}
	if err := e.db.Create(&item).Error; err != nil {
		t.Fatal(err)
	}

	exp, err := e.svc.Export(context.Background(), e.owner)
	if err != nil {
		t.Fatal(err)
	}
	if len(exp.Watchlists) != 2 {
		t.Fatalf("export = %+v", exp)
	}
	for _, l := range exp.Watchlists {
		if len(l.Items) != 0 {
			t.Errorf("list %q should have no exportable items, got %+v", l.Title, l.Items)
		}
	}
}

func TestImportCreatesNewPrivateLists(t *testing.T) {
	e := newEnv(t)
	res, err := e.svc.Import(context.Background(), e.owner, []ExportList{
		{Title: "Favourites", Description: "Keep", Type: domain.WatchlistTypeMovie,
			Items: []ExportItem{{TMDBID: 603, Notes: "one"}, {TMDBID: 497}}},
		{Title: "Queue", Type: domain.WatchlistTypeShow, Items: []ExportItem{{TMDBID: 1396}}},
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(res) != 2 || res[0].Title != "Favourites" || res[0].Items != 2 || res[0].Skipped != 0 ||
		res[1].Title != "Queue" || res[1].Items != 1 {
		t.Fatalf("results = %+v", res)
	}

	var lists []domain.Watchlist
	if err := e.db.Order("title").Find(&lists).Error; err != nil {
		t.Fatal(err)
	}
	if len(lists) != 2 {
		t.Fatalf("lists = %+v", lists)
	}
	for _, l := range lists {
		if l.OwnerID != e.owner || l.Privacy != domain.PrivacyPrivate || l.ShareToken == "" {
			t.Errorf("list %+v should be a fresh private list owned by the importer", l)
		}
	}

	var fav domain.Watchlist
	if err := e.db.Where("title = ?", "Favourites").First(&fav).Error; err != nil {
		t.Fatal(err)
	}
	var items []domain.WatchlistItem
	if err := e.db.Where("watchlist_id = ?", fav.ID).Order("position").Find(&items).Error; err != nil {
		t.Fatal(err)
	}
	if len(items) != 2 || items[0].Position != 0 || items[1].Position != 1 ||
		items[0].Notes != "one" || items[1].Notes != "" || items[0].ItemType != domain.WatchlistTypeMovie {
		t.Errorf("items = %+v", items)
	}
	var m domain.Movie
	if err := e.db.First(&m, "tmdb_id = ?", 603).Error; err != nil || m.Title != "Movie 603" {
		t.Errorf("movie should be resolved through the catalog: %+v, %v", m, err)
	}

	// The round trip: an export of the importer mirrors what went in.
	exp, err := e.svc.Export(context.Background(), e.owner)
	if err != nil {
		t.Fatal(err)
	}
	byTitle := map[string]ExportList{}
	for _, l := range exp.Watchlists {
		byTitle[l.Title] = l
	}
	if len(byTitle) != 2 {
		t.Fatalf("export = %+v", exp.Watchlists)
	}
	if f := byTitle["Favourites"]; f.Description != "Keep" || f.Type != domain.WatchlistTypeMovie ||
		len(f.Items) != 2 || f.Items[0].TMDBID != 603 || f.Items[0].Notes != "one" || f.Items[1].TMDBID != 497 {
		t.Errorf("favourites = %+v", f)
	}
	if q := byTitle["Queue"]; q.Type != domain.WatchlistTypeShow || len(q.Items) != 1 || q.Items[0].TMDBID != 1396 {
		t.Errorf("queue = %+v", q)
	}
}

func TestImportSkipsRepeatedTitles(t *testing.T) {
	e := newEnv(t)
	res, err := e.svc.Import(context.Background(), e.owner, []ExportList{{
		Title: "Dupes", Type: domain.WatchlistTypeMovie,
		Items: []ExportItem{{TMDBID: 603}, {TMDBID: 603, Notes: "again"}, {TMDBID: 497}},
	}})
	if err != nil {
		t.Fatal(err)
	}
	if len(res) != 1 || res[0].Items != 2 || res[0].Skipped != 1 {
		t.Fatalf("results = %+v", res)
	}
	var count int64
	if err := e.db.Model(&domain.WatchlistItem{}).Count(&count).Error; err != nil {
		t.Fatal(err)
	}
	if count != 2 {
		t.Errorf("items = %d, want 2", count)
	}
}

func TestImportValidation(t *testing.T) {
	e := newEnv(t)
	items := func(n int) []ExportItem {
		out := make([]ExportItem, n)
		for i := range out {
			out[i] = ExportItem{TMDBID: int64(i + 1)}
		}
		return out
	}
	cases := []struct {
		name  string
		lists []ExportList
	}{
		{"none", nil},
		{"empty title", []ExportList{{Type: domain.WatchlistTypeMovie}}},
		{"long description", []ExportList{{Title: "T", Description: strings.Repeat("x", maxDescriptionLen+1), Type: domain.WatchlistTypeMovie}}},
		{"bad type", []ExportList{{Title: "T", Type: "book"}}},
		{"zero tmdb id", []ExportList{{Title: "T", Type: domain.WatchlistTypeMovie, Items: []ExportItem{{TMDBID: 0}}}}},
		{"negative tmdb id", []ExportList{{Title: "T", Type: domain.WatchlistTypeMovie, Items: []ExportItem{{TMDBID: -1}}}}},
		{"long notes", []ExportList{{Title: "T", Type: domain.WatchlistTypeMovie, Items: []ExportItem{{TMDBID: 1, Notes: strings.Repeat("n", maxNotesLen+1)}}}}},
		{"over the item cap", []ExportList{{Title: "T", Type: domain.WatchlistTypeMovie, Items: items(maxImportItems + 1)}}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if _, err := e.svc.Import(context.Background(), e.owner, tc.lists); err == nil {
				t.Error("want an error")
			}
		})
	}
	var count int64
	if err := e.db.Model(&domain.Watchlist{}).Count(&count).Error; err != nil {
		t.Fatal(err)
	}
	if count != 0 {
		t.Errorf("invalid imports created %d lists", count)
	}
}

func TestExportQueryFailure(t *testing.T) {
	e := newEnv(t)
	e.newList(t, domain.WatchlistTypeMovie)
	testutil.FailOn(t, e.db, "query", "watchlists")
	if _, err := e.svc.Export(context.Background(), e.owner); !errors.Is(err, testutil.ErrInjected) {
		t.Errorf("got %v", err)
	}
}

func assertNoLists(t *testing.T, e *env) {
	t.Helper()
	var count int64
	if err := e.db.Model(&domain.Watchlist{}).Count(&count).Error; err != nil {
		t.Fatal(err)
	}
	if count != 0 {
		t.Errorf("failed imports created %d lists", count)
	}
}

func TestImportAllOrNothing(t *testing.T) {
	good := ExportList{Title: "G", Type: domain.WatchlistTypeMovie, Items: []ExportItem{{TMDBID: 603}}}
	show := ExportList{Title: "S", Type: domain.WatchlistTypeShow, Items: []ExportItem{{TMDBID: 1396}}}

	// A bad second list means the good first one is not created either.
	e := newEnv(t)
	if _, err := e.svc.Import(context.Background(), e.owner, []ExportList{good, {Title: "", Type: domain.WatchlistTypeMovie}}); err == nil {
		t.Fatal("want error")
	}
	assertNoLists(t, e)

	// A catalog failure — for a movie or a show — creates nothing.
	e = newEnv(t)
	e.cat.err = errors.New("boom")
	if _, err := e.svc.Import(context.Background(), e.owner, []ExportList{good}); err == nil {
		t.Fatal("want error")
	}
	if _, err := e.svc.Import(context.Background(), e.owner, []ExportList{show}); err == nil {
		t.Fatal("want error")
	}
	assertNoLists(t, e)
	e.cat.err = nil

	// A failure while storing a list creates nothing.
	e = newEnv(t)
	testutil.FailOn(t, e.db, "create", "watchlists")
	if _, err := e.svc.Import(context.Background(), e.owner, []ExportList{good}); err == nil {
		t.Fatal("want error")
	}
	assertNoLists(t, e)

	// A failure while storing an item rolls the lists back too.
	e = newEnv(t)
	testutil.FailOn(t, e.db, "create", "watchlist_items")
	if _, err := e.svc.Import(context.Background(), e.owner, []ExportList{good}); err == nil {
		t.Fatal("want error")
	}
	assertNoLists(t, e)
}
