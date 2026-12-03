# MGRender

Biblioteca para renderização de templates HTML em aplicações Go.

O MGRender permite configurar arquivos e dados globais no `main` e criar um `Context` independente para cada requisição HTTP.

## Características

* Renderização de templates HTML
* Layout padrão definido na criação do `Renderer`
* Dados globais compartilhados entre páginas
* Arquivos globais compartilhados entre páginas
* Contexto independente por requisição
* Compatível com `net/http`
* Compatível com roteadores como Chi
* Seguro para uso concorrente, desde que valores mutáveis aninhados não sejam alterados pelos handlers
* Cache de templates opcional, com invalidação explícita e controle de geração
* Leitura opcional de templates via `embed.FS`/`fs.FS`
* Mensagens de erro genéricas para o cliente e error handler configurável
* Validação de caminhos, root opcional e canonicalização de symlinks
* Sem dependências externas

## Instalação

```bash
go get github.com/profmugomes/mgrender/v3
```

## Compatibilidade

* Go 1.27.2+
* `net/http`
* Sistema de arquivos do host ou `embed.FS`/`fs.FS`
* Roteadores compatíveis com `net/http`
* Chi e outros roteadores que utilizem `http.Handler` ou `http.HandlerFunc`

O MGRender não possui dependências externas.

## 👤 Autor

**Murilo Gomes**

- YouTube: https://youtube.com/@profmugomes
- Twitch: https://twitch.tv/profmurilogomes
- Blog: https://www.profmugomes.com.br

---

## License

Copyright (c) 2026 Murilo Gomes <profmugomes.com.br>

Licensed under the [MIT](LICENSE) license.

All contributions to the MGRender are subject to this license.
