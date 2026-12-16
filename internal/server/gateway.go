package server

import (
	"github.com/mtt-project/mtt/internal/gateway"
)

func (s *Server) initGateway() {
	s.gw = gateway.New(gateway.Deps{
		Edition:     "plus",
		Store:       s.d.Store,
		Auth:        s.d.Auth,
		MetaTube:    s.d.MetaTube,
		Trailers:    s.d.Trailers,
		MediaServer: s.d.MediaServer,
		GetSettings: s.getSettings,
		CustomPosterLookup: func(provider, id string) string {
			if m, err := s.d.Store.FindMediaByProviderID(provider, id); err == nil && m != nil && m.CropPos >= 0 && m.PosterPath != "" {
				return m.PosterPath
			}
			return ""
		},
	})
}

func (s *Server) registerGatewayRoutes() {
	s.gw.RegisterGatewayRoutes(s.mux)
}
