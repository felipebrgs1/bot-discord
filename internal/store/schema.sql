-- Histórico, configuração, souls e blocos de memória. Roda a cada subida: tudo
-- IF NOT EXISTS. messages e members nasceram no serviço de memória em Python, por
-- isso as colunas novas entram com ALTER TABLE.
CREATE TABLE IF NOT EXISTS messages (
	message_id TEXT PRIMARY KEY,
	channel_id TEXT NOT NULL,
	seq BIGINT NOT NULL,
	author_id TEXT NOT NULL,
	author_name TEXT NOT NULL,
	body TEXT NOT NULL,
	created_at TIMESTAMPTZ NOT NULL,
	from_bot BOOLEAN NOT NULL DEFAULT FALSE
);
CREATE INDEX IF NOT EXISTS messages_channel_seq ON messages (channel_id, seq);
CREATE SEQUENCE IF NOT EXISTS messages_seq OWNED BY messages.seq;
ALTER TABLE messages ALTER COLUMN seq SET DEFAULT nextval('messages_seq');
ALTER TABLE messages ADD COLUMN IF NOT EXISTS reply_to TEXT;

-- Texto para busca por palavra: sem acento e sem pontuação, como text.SearchTerms deixa os termos.
CREATE OR REPLACE FUNCTION search_text(body TEXT) RETURNS TEXT LANGUAGE sql IMMUTABLE AS $$
	SELECT regexp_replace(lower(translate(body,
		'áàâãäåéèêëíìîïóòôõöúùûüçñÁÀÂÃÄÅÉÈÊËÍÌÎÏÓÒÔÕÖÚÙÛÜÇÑ',
		'aaaaaaeeeeiiiiooooouuuucnAAAAAAEEEEIIIIOOOOOUUUUCN')), '[^[:alnum:]]+', ' ', 'g')
$$;
ALTER TABLE messages ADD COLUMN IF NOT EXISTS body_tsv TSVECTOR
	GENERATED ALWAYS AS (to_tsvector('pg_catalog.simple', search_text(body))) STORED;
CREATE INDEX IF NOT EXISTS messages_body_tsv ON messages USING gin (body_tsv);

-- Quem já falou em cada canal, com todos os nomes que usou.
CREATE TABLE IF NOT EXISTS members (
	channel_id TEXT NOT NULL,
	author_id TEXT NOT NULL,
	display_name TEXT NOT NULL,
	names TEXT[] NOT NULL,
	last_seen TIMESTAMPTZ NOT NULL,
	PRIMARY KEY (channel_id, author_id)
);

-- value: JSON.
CREATE TABLE IF NOT EXISTS config (
	key TEXT PRIMARY KEY,
	value TEXT NOT NULL,
	updated_at TIMESTAMPTZ NOT NULL DEFAULT now()
);

-- Souls: complemento da personalidade, trocável por canal.
CREATE TABLE IF NOT EXISTS souls (
	name TEXT PRIMARY KEY,
	body TEXT NOT NULL,
	updated_at TIMESTAMPTZ NOT NULL DEFAULT now()
);
CREATE TABLE IF NOT EXISTS channel_soul (
	channel_id TEXT PRIMARY KEY,
	soul_name TEXT NOT NULL
);

-- Memória explícita. scope: group (owner_id = canal) ou user (owner_id = pessoa).
CREATE TABLE IF NOT EXISTS memory_blocks (
	scope TEXT NOT NULL,
	owner_id TEXT NOT NULL,
	entries TEXT[] NOT NULL,
	updated_at TIMESTAMPTZ NOT NULL DEFAULT now(),
	PRIMARY KEY (scope, owner_id)
);
CREATE TABLE IF NOT EXISTS memory_block_versions (
	id BIGINT GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
	scope TEXT NOT NULL,
	owner_id TEXT NOT NULL,
	entries TEXT[] NOT NULL,
	reason TEXT NOT NULL DEFAULT '',
	created_at TIMESTAMPTZ NOT NULL DEFAULT now()
);
CREATE INDEX IF NOT EXISTS memory_block_versions_owner ON memory_block_versions (scope, owner_id);

-- Imagens que cada pessoa gerou no dia, para o limite diário.
CREATE TABLE IF NOT EXISTS image_usage (
	author_id TEXT NOT NULL,
	day DATE NOT NULL,
	used INTEGER NOT NULL,
	PRIMARY KEY (author_id, day)
);
