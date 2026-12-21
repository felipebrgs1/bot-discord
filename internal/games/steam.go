package games

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"net/http"
	"net/url"
	"regexp"
	"slices"
	"strings"
	"time"
)

// Steam lê bibliotecas pela Web API (chave em https://steamcommunity.com/dev/apikey):
// a página de jogos do perfil exige login.
type Steam struct {
	Key string

	baseURL string
}

// Profile é o perfil pelo nome personalizado (/id/<nome>) ou pelo SteamID64 (/profiles/<17 dígitos>).
type Profile struct{ Vanity, ID string }

func (p Profile) String() string { return cmp.Or(p.Vanity, p.ID) }

// Game é um jogo da biblioteca; Recent são os minutos das últimas 2 semanas.
type Game struct {
	Name            string
	Minutes, Recent int
}

var profileURL = regexp.MustCompile(`(?i)^(?:https?://)?(?:www\.)?steamcommunity\.com/(?:id/([\w-]+)|profiles/(\d{17}))(?:[/?#\s]|$)`)

func ParseProfile(s string) (Profile, bool) {
	m := profileURL.FindStringSubmatch(strings.TrimSpace(s))
	if m == nil {
		return Profile{}, false
	}
	return Profile{Vanity: m[1], ID: m[2]}, true
}

// Library devolve os jogos do perfil; perfil inexistente, privado ou vazio é erro com texto para o usuário.
func (s *Steam) Library(ctx context.Context, p Profile) ([]Game, error) {
	if s.Key == "" {
		return nil, errors.New("Steam não configurada (STEAM_API_KEY)")
	}
	id := p.ID
	if id == "" {
		var found struct {
			Response struct {
				Success int    `json:"success"`
				SteamID string `json:"steamid"`
			} `json:"response"`
		}
		if err := s.get(ctx, "ISteamUser/ResolveVanityURL/v1", url.Values{"vanityurl": {p.Vanity}}, &found); err != nil {
			return nil, err
		}
		if found.Response.Success != 1 || found.Response.SteamID == "" {
			return nil, errors.New("não achei esse perfil na Steam")
		}
		id = found.Response.SteamID
	}
	var owned struct {
		Response struct {
			Count *int `json:"game_count"`
			Games []struct {
				Name   string `json:"name"`
				Total  int    `json:"playtime_forever"`
				Recent int    `json:"playtime_2weeks"`
			} `json:"games"`
		} `json:"response"`
	}
	if err := s.get(ctx, "IPlayerService/GetOwnedGames/v1", url.Values{"steamid": {id}, "include_appinfo": {"1"}, "include_played_free_games": {"1"}}, &owned); err != nil {
		return nil, err
	}
	// Com os detalhes privados a API devolve "response" vazio, sem game_count.
	if owned.Response.Count == nil {
		return nil, errors.New("a biblioteca desse perfil está privada. Na Steam: Editar perfil > Privacidade > Detalhes dos jogos > Público.")
	}
	var games []Game
	for _, g := range owned.Response.Games {
		if g.Name != "" {
			games = append(games, Game{g.Name, g.Total, g.Recent})
		}
	}
	if len(games) == 0 {
		return nil, errors.New("esse perfil não tem jogos na biblioteca")
	}
	return games, nil
}

func (s *Steam) get(ctx context.Context, path string, query url.Values, out any) error {
	ctx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	query.Set("key", s.Key)
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, cmp.Or(s.baseURL, "https://api.steampowered.com")+"/"+path+"/?"+query.Encode(), nil)
	if err != nil {
		return errors.New("Steam: endereço inválido")
	}
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		// O erro do cliente HTTP traz a URL, e a URL leva a chave.
		var failure *url.Error
		if errors.As(err, &failure) {
			err = failure.Err
		}
		return fmt.Errorf("Steam: %w", err)
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusOK {
		return fmt.Errorf("Steam HTTP %d", res.StatusCode)
	}
	return json.NewDecoder(res.Body).Decode(out)
}

const (
	briefTop  = 30  // jogos listados com horas
	briefRest = 150 // nomes em cada lista sem horas
)

// Brief resume a biblioteca para o modelo: gosto (horas), momento (recentes) e o que a pessoa já tem.
func Brief(games []Game) string {
	var played, recent, untouched []Game
	for _, g := range games {
		if g.Minutes > 0 {
			played = append(played, g)
		} else {
			untouched = append(untouched, g)
		}
		if g.Recent > 0 {
			recent = append(recent, g)
		}
	}
	slices.SortStableFunc(played, func(a, b Game) int { return b.Minutes - a.Minutes })
	slices.SortStableFunc(recent, func(a, b Game) int { return b.Recent - a.Recent })
	top := played[:min(briefTop, len(played))]
	out := fmt.Sprintf("Biblioteca da Steam: %d jogos.", len(games))
	for _, section := range []struct{ title, body string }{
		{"Mais jogados:", hoursList(top, func(g Game) int { return g.Minutes })},
		{"Jogados nas últimas 2 semanas:", hoursList(recent[:min(briefTop, len(recent))], func(g Game) int { return g.Recent })},
		{"Também na biblioteca (pouco jogados):", nameList(played[len(top):])},
		{"Na biblioteca e nunca jogados:", nameList(untouched)},
	} {
		if section.body != "" {
			out += "\n\n" + section.title + "\n" + section.body
		}
	}
	return out
}

func hoursList(games []Game, minutes func(Game) int) string {
	var lines []string
	for _, g := range games {
		hours := max(0.1, math.Round(float64(minutes(g))/6)/10)
		lines = append(lines, "- "+g.Name+": "+strings.Replace(fmt.Sprintf("%v", hours), ".", ",", 1)+" h")
	}
	return strings.Join(lines, "\n")
}

func nameList(games []Game) string {
	var names []string
	for _, g := range games[:min(briefRest, len(games))] {
		names = append(names, g.Name)
	}
	out := strings.Join(names, "; ")
	if hidden := len(games) - len(names); hidden > 0 {
		out += fmt.Sprintf(" (e mais %d)", hidden)
	}
	return out
}
