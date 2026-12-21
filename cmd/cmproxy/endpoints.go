package main

import (
	"context"
	"math/rand"
	"net"
	"net/netip"
	"strconv"
	"time"
)

// Главная цель — engage.cloudflareclient.com:порт. wireguard-go не умеет резолвить
// имя в endpoint, поэтому резолвим сами (только IPv4) и подставляем IP.
// Если DNS недоступен или порт заблокирован — перебираем известные диапазоны WARP.
const warpHost = "engage.cloudflareclient.com"

// Порты, которые пробуем в первую очередь.
var priorityPorts = []int{2408, 500, 1701, 4500}

// Все известные порты WARP.
var allPorts = []int{
	500, 854, 859, 864, 878, 880, 890, 891, 894, 903, 908, 928, 934, 939, 942, 943,
	945, 946, 955, 968, 987, 988, 1002, 1010, 1014, 1018, 1070, 1074, 1180, 1387,
	1701, 1843, 2371, 2408, 2506, 3138, 3476, 3581, 3854, 4177, 4198, 4233, 4500,
	5279, 5956, 7103, 7152, 7156, 7281, 7559, 8319, 8742, 8854, 8886,
}

// /24-подсети WARP (последний октет подбирается случайно).
var warpRanges = []string{
	"162.159.192", "162.159.195",
	"8.6.112", "8.34.70", "8.34.146", "8.35.211", "8.39.125", "8.39.204", "8.39.214", "8.47.69",
	"188.114.96", "188.114.97", "188.114.98", "188.114.99",
}

const randomEndpointCount = 48

func resolveWarpHost(ctx context.Context) []string {
	rctx, cancel := context.WithTimeout(ctx, 4*time.Second)
	defer cancel()
	addrs, err := net.DefaultResolver.LookupNetIP(rctx, "ip4", warpHost)
	if err != nil {
		return nil
	}
	var out []string
	for _, a := range addrs {
		if a.Is4() && len(out) < 2 {
			out = append(out, a.String())
		}
	}
	return out
}

func randomEndpoint() string {
	base := warpRanges[rand.Intn(len(warpRanges))]
	ip := base + "." + strconv.Itoa(1+rand.Intn(254))
	port := allPorts[rand.Intn(len(allPorts))]
	if rand.Intn(2) == 0 {
		port = priorityPorts[rand.Intn(len(priorityPorts))]
	}
	return net.JoinHostPort(ip, strconv.Itoa(port))
}

// endpointCandidates — упорядоченный список IP:порт без повторов:
// 1) последний рабочий; 2) IP из DNS для engage.cloudflareclient.com × приоритетные порты;
// 3) IP из регистрации; 4) случайные адреса из диапазонов × случайные порты.
func endpointCandidates(ctx context.Context, c Config) []string {
	seen := map[string]bool{}
	var out []string
	add := func(s string) {
		if _, err := netip.ParseAddrPort(s); err != nil || seen[s] {
			return
		}
		seen[s] = true
		out = append(out, s)
	}

	if c.LastEndpoint != "" {
		add(c.LastEndpoint)
	}
	ips := resolveWarpHost(ctx)
	for _, p := range priorityPorts {
		for _, ip := range ips {
			add(net.JoinHostPort(ip, strconv.Itoa(p)))
		}
	}
	for _, p := range priorityPorts {
		add(net.JoinHostPort(c.EndpointIP, strconv.Itoa(p)))
	}
	for i := 0; i < randomEndpointCount*3 && len(out) < 60; i++ {
		add(randomEndpoint())
	}
	return out
}
