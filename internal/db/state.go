package db

import (
	"context"
	"log"

	"github.com/gabrielamb2k/Multiplayer-market-trading/internal/user"
	"github.com/jackc/pgx/v5/pgxpool"
)

// LoadState viaja ao PostgreSQL e reconstrói o cofre na memória RAM do motor
func LoadState(ctx context.Context, pool *pgxpool.Pool, um *user.UserManager) {
	log.Println("🔄 Iniciando Warm-up: Sincronizando PostgreSQL com a Memória...")

	// 1. Carregar Utilizadores e Saldos
	rows, err := pool.Query(ctx, "SELECT id, saldo FROM users")
	if err != nil {
		log.Fatalf("Falha crítica ao buscar utilizadores: %v", err)
	}
	defer rows.Close()

	for rows.Next() {
		var id string
		var saldo int64
        
        // A forma correta de ler a linha
    	if err := rows.Scan(&id, &saldo); err != nil {
			log.Fatalf("Erro ao mapear utilizador: %v", err)
		}

		um.Users[id] = &user.User{
			Id:              id,
			Saldo:           saldo,
			Inventory:       make(map[string]int64),
			InventoryCativo: make(map[string]int64),
		}
	}

	// 2. Carregar Inventário (Ações em Carteira)
	invRows, err := pool.Query(ctx, "SELECT user_id, ticker, quantity FROM inventory")
	if err != nil {
		log.Fatalf("Falha crítica ao buscar inventário: %v", err)
	}
	defer invRows.Close()

	for invRows.Next() {
		var userId, ticker string
		var qty int64
		if err := invRows.Scan(&userId, &ticker, &qty); err != nil {
			log.Fatalf("Erro ao mapear inventário: %v", err)
		}

		// Valida se o utilizador já está na memória antes de entregar a ação
		if u, exists := um.Users[userId]; exists {
			u.Inventory[ticker] = qty
		}
	}

	log.Printf("✅ Warm-up Concluído: Cofre carregado com sucesso!")
}
