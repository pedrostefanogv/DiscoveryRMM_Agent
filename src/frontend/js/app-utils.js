"use strict";

var APP_LOCALE_TAGS = {
  "pt-br": "pt-BR",
  "en-us": "en-US",
};

var APP_I18N_DICTIONARY = {
  "pt-br": {
    "app.name": "Discovery",
    "app.serviceVersionMismatch": "UI e serviço em versões diferentes (UI {ui} · serviço {service}). Rode o instalador para atualizar os dois.",
    "action.collapseMenu": "Colapsar menu",
    "action.maximizeRestore": "Maximizar ou restaurar",
    "action.closeToTray": "Fechar para tray",
    "action.toggleTheme": "Alternar tema",
    "action.refresh": "Atualizar",
    "action.refreshList": "Atualizar Lista",
    "action.refreshStatus": "Atualizar Status",
    "action.reloadCatalog": "Atualizar",
    "action.home": "Inicio",
    "action.checkUpdates": "Verificar Atualizacoes",
    "action.checkAgentUpdate": "Verificar Atualizacao do Agente",
    "action.installUpdateNow": "Atualizar agora",
    "action.upgradeSelected": "Atualizar Selecionados",
    "action.selectAll": "Selecionar todos",
    "action.previous": "Anterior",
    "action.next": "Proxima",
    "action.close": "Fechar",
    "action.install": "Instalar",
    "action.reinstall": "Reinstalar",
    "action.remove": "Remover",
    "action.update": "Atualizar",
    "action.send": "Enviar",
    "action.stop": "Stop",
    "action.clear": "Limpar",
    "action.clearChat": "Limpar Chat",
    "action.openFullscreen": "Abrir em tela cheia",
    "action.viewTools": "Ver Ferramentas",
    "action.testConfiguration": "Testar Configuração",
    "action.saveConfiguration": "Salvar Configuração",
    "action.testConnection": "Testar Conexão",
    "action.goToP2P": "Ir para P2P",
    "action.goToPSADT": "Ir para Notificações",
    "action.collectInventory": "Coletar Inventário",
    "action.refreshPolicy": "Atualizar Policy",
    "action.newTicket": "+ Novo Chamado",
    "action.newTicketTooltip": "Novo Chamado",
    "action.sendTicket": "Enviar Chamado",
    "action.sendComment": "Enviar Comentário",
    "action.closeTicket": "Fechar Chamado",
    "action.back": "Voltar",
    "action.cancel": "Cancelar",
    "action.backToForm": "Voltar ao formulário",
    "action.openP2PDebug": "Abrir P2P Debug",
    "action.p2pRescanPeers": "Pesquisar peers",
    "tab.status": "Status",
    "tab.store": "Loja",
    "tab.updates": "Atualizações",
    "tab.files": "Arquivos",
    "tab.inventory": "Inventário",
    "tab.logs": "Logs",
    "tab.chat": "Chat IA",
    "tab.support": "Suporte",
    "tab.knowledge": "Base de Conhecimento",
    "tab.supportChat": "Atendimento ao vivo",
    "tab.automation": "Automação",
    "tab.debug": "Debug",
    "tab.sensors": "Sensores",
    "tab.psadt": "Notificações",
    "tab.p2p": "P2P",
    "tab.zeroTouchConfig": "Zero-Touch",
    "theme.dark": "Tema Escuro",
    "theme.light": "Tema Claro",
    "theme.modeSystem": "Tema: seguir o sistema (clique para alternar)",
    "theme.modeLight": "Tema: claro (clique para alternar)",
    "theme.modeDark": "Tema: escuro (clique para alternar)",
    "topbar.service": "Runtime",
    "topbar.serviceHealthTitle": "Status do Runtime local (tray icon)",
    "window.meta.pc": "PC",
    "window.meta.server": "Servidor",
    "window.meta.connection": "Conexão",
    "common.loading": "Carregando...",
    "common.loadingStatus": "Carregando status...",
    "common.verifying": "Verificando...",
    "common.awaiting": "Aguardando...",
    "common.online": "Online",
    "common.offline": "Offline",
    "common.degraded": "Degradado",
    "common.unavailable": "Indisponível",
    "common.disabled": "Desabilitado",
    "common.idle": "Em espera",
    "common.healthy": "Saudável",
    "common.noAdditionalInfo": "Sem informações adicionais.",
    "common.noOutput": "(sem saída)",
    "common.unknown": "Desconhecido",
    "common.notAvailable": "N/A",
    "common.error": "Erro",
    "common.yes": "Sim",
    "common.no": "Não",
    "pagination.pageOne": "Página 1",
    "pagination.page": "Página {page} de {total}",
    "field.name": "Nome",
    "field.type": "Tipo",
    "field.source": "Origem",
    "field.status": "Status",
    "field.user": "Usuário",
    "field.version": "Versão",
    "field.publisher": "Publisher",
    "field.installId": "ID Instalação",
    "field.serial": "Serial",
    "field.installSource": "Origem Instalação",
    "field.installDate": "Data Instalação",
    "field.origin": "Origem",
    "field.action": "Ação",
    "field.currentVersion": "Versão Atual",
    "field.availableVersion": "Versão Disponível",
    "field.category": "Categoria",
    "field.department": "Departamento",
    "field.template": "Modelo de chamado",
    "field.priority": "Prioridade",
    "field.description": "Descrição",
    "field.rating": "Avaliação",
    "field.process": "Processo",
    "field.protocol": "Protocolo",
    "field.address": "Endereço",
    "field.port": "Porta",
    "field.local": "Local",
    "field.remote": "Remoto",
    "field.id": "ID",
    "field.path": "Path",
    "field.args": "Args",
    "field.family": "Family",
    "field.os": "SO",
    "field.osVersion": "Versão",
    "field.osBuildPlatform": "Build e plataforma",
    "field.components": "Componentes",
    "field.problems": "Problemas",
    "field.realtime": "Realtime",
    "field.connectedAgents": "Agentes P2P conectados",
    "field.lastInventory": "Último inventário",
    "field.serverPong": "Último ping do servidor",
    "field.nonCriticalTraffic": "Tráfego não crítico",
    "field.nonCriticalUntil": "Adiado até",
    "field.buildDate": "Data do build",
    "field.commit": "Commit",
    "field.lastCheck": "Última verificação",
    "field.updateState": "Estado",
    "field.lastUpdateCheck": "Última verificação",
    "field.pendingVersion": "Versão pendente",
    "field.osEdition": "Edição",
    "field.provisionedAgents": "Zero Touch",
    "field.p2pBytes": "Bytes P2P (up / down)",
    "field.p2pActive": "P2P ativo",
    "field.realtimeMessage": "Mensagem",
    "logs.empty": "(sem logs)",
    "logs.emptyOrigin": "(sem logs para a origem selecionada)",
    "logs.cleared": "Logs limpos",
    "logs.clearError": "Erro ao limpar logs: {error}",
    "logs.subtitle": "Terminal de logs",
    "logs.filterByOrigin": "Filtrar logs por origem",
    "logs.origin.all": "Todas",
    "logs.origin.other": "Outros",
    "provisioning.title": "Agente aguardando provisionamento",
    "provisioning.message":
      "Este agente esta aguardando provisionamento pela equipe de TI ou suporte.",
    "provisioning.footnote":
      "Se esta mensagem persistir, entre em contato com a equipe de TI ou suporte.",
    "provisioning.approval.title": "Aguardando aprovação para integração",
    "provisioning.approval.message":
      "Dispositivo provisionado, aguardando aprovação da equipe de TI para integração com o servidor.",
    "provisioning.approval.footnote":
      "A integração será liberada automaticamente após a aprovação. Caso essa mensagem persista, entre em contato com a equipe de TI.",
    "serverAuth.pending.message":
      "O agente já recebeu o token de comunicação, mas este dispositivo ainda não foi liberado no servidor. Enquanto a liberação não acontecer, as áreas que dependem do servidor (Loja, Suporte, Base de Conhecimento) ficam indisponíveis — os erros deixam de aparecer e esta mensagem permanece.",
    "serverAuth.pending.store":
      "A loja de aplicativos será carregada automaticamente assim que o servidor liberar este dispositivo.",
    "serverAuth.pending.tickets":
      "Os chamados serão carregados automaticamente assim que o servidor liberar este dispositivo.",
    "serverAuth.pending.knowledge":
      "Os artigos serão carregados automaticamente assim que o servidor liberar este dispositivo.",
    "provisioning.completed": "Provisionamento concluído. Interface liberada.",
    "provisioning.approved.toast": "Configuração recebida — agente integrado com o servidor.",
    "provisioning.refresh": "Verificar novamente",
    "files.title": "Arquivos",
    "files.subtitle": "Arquivos e instaladores disponibilizados para este equipamento (Global → Cliente → Site).",
    "files.searchPlaceholder": "Buscar por nome, arquivo, pasta ou descrição...",
    "files.searchLabel": "Buscar arquivo",
    "files.clearSearch": "Limpar busca",
    "files.scopeFilterLabel": "Filtrar por escopo",
    "files.scopeAll": "Todos os escopos",
    "files.scopeGlobal": "Global",
    "files.scopeClient": "Cliente",
    "files.scopeSite": "Site",
    "files.sortLegend": "Ordenar arquivos",
    "files.sortNameAsc": "Nome (A–Z)",
    "files.sortSizeDesc": "Maior tamanho",
    "files.sortSizeAsc": "Menor tamanho",
    "files.sortNameShort": "A–Z",
    "files.sortSizeDescShort": "Maior",
    "files.sortSizeAscShort": "Menor",
    "files.viewModeLegend": "Modo de exibição",
    "files.viewModeList": "Lista",
    "files.viewModeGrid": "Miniaturas",
    "files.breadcrumbLabel": "Navegação de pastas",
    "files.home": "Início",
    "files.folderCountOne": "1 arquivo",
    "files.folderCountMany": "{count} arquivos",
    "files.openFolderAria": "Abrir pasta {name} ({countLabel})",
    "files.loading": "Carregando arquivos...",
    "files.loadError": "Erro ao carregar arquivos: {error}",
    "files.retry": "Tentar novamente",
    "files.emptyAll": "Nenhum arquivo disponível para este equipamento.",
    "files.emptySearch": "Nenhum arquivo corresponde à busca.",
    "files.emptyFolder": "Nenhum arquivo nesta pasta.",
    "files.clearFilters": "Limpar filtros",
    "files.goHome": "Ir para o início",
    "files.saveAs": "Salvar como",
    "files.saveAsAria": "Salvar {name} como",
    "files.downloadingBtn": "Baixando...",
    "files.preparingDownload": "Preparando download...",
    "files.downloadingProgress": "Baixando: {pct}% ({written}{total})",
    "files.cancelDownload": "Cancelar",
    "files.cancellingDownload": "Cancelando...",
    "files.downloadDoneVerified": "✓ Concluído e verificado (SHA-256)",
    "files.downloadDone": "✓ Download concluído",
    "files.downloadDoneShort": "✓ Salvo",
    "files.downloadFailed": "Falha: {error}",
    "files.downloadDoneToast": "Download concluído: {name}",
    "files.downloadErrorStatus": "Erro no download de {name}: {error}",
    "files.openFolder": "Abrir pasta",
    "files.openFolderError": "Não foi possível abrir a pasta: {error}",
    "files.dismissStatus": "Dispensar aviso",
    "files.originFolderTitle": "Pasta de origem",
    "files.goToFolderAria": "Abrir pasta {folder}",
    "files.progressAria": "Progresso do download de {name}",
    "files.backFolder": "Voltar",
    "files.backFolderAria": "Voltar para a pasta anterior",
    "status.summary": "Resumo rápido de saúde do agente",
    "status.connectionTitle": "Status do Agente",
    "status.awaitingRead": "Aguardando leitura do status.",
    "status.applicationTitle": "Aplicação",
    "status.agentUpdateTitle": "Atualização do Agente",
    "status.systemTitle": "Sistema",
    "status.realtimeTitle": "Realtime e Integração",
    "status.localComputer": "Computador local",
    "status.transportState": "Transporte",
    "status.disconnected": "Desconectado",
    "status.onlineSignal": "Sinal de online",
    "status.failedRead": "Falha na leitura de status",
    "status.couldNotLoadAgentStatus":
      "Não foi possível carregar o status do agente.",
    "status.nonCriticalDeferred": "Adiado",
    "status.nonCriticalDeferredUntil": "Tráfego postergado até {until}",
    "status.nonCriticalNormal": "Normal",
    "status.nonCriticalReason": "Motivo do adiamento",
    "status.checkingUpdate": "Verificando atualização...",
    "status.notCheckedYet": "Nunca verificado",
    "status.updatePendingReady": "Atualização {version} pronta para instalação.",
    "status.updatePendingDeferred":
      "Atualização {version} pronta — será instalada quando a janela estiver minimizada/no tray.",
    "status.installingUpdate": "Iniciando atualização...",
    "status.updateDeferred": "Aguardando janela livre",
    "status.updatePendingInstall": "Atualização pendente de instalação",
    "status.updateDeferredDetail":
      "Há uma atualização pronta, mas ela será instalada apenas quando a janela do agente estiver minimizada ou no tray (desde {since}).",
    "store.searchPlaceholder": "Pesquisar aplicativo por nome, id ou publisher",
    "store.synced": "Loja atualizada por sync{variant}",
    "store.newDataSync": "Novos dados da loja recebidos via sync",
    "store.noPackagesFound": "Nenhum pacote encontrado",
    "store.adjustSearchFilter": "Ajuste o filtro de busca.",
    "store.noDescription": "Sem descrição",
    "store.packageId": "ID: {id}",
    "store.catalogLoading": "Carregando catálogo...",
    "store.catalogRefreshing": "Atualizando catálogo no servidor...",
    "store.checkingInstalled": "Verificando apps instalados...",
    "store.catalogLoaded": "Catálogo carregado.",
    "store.appsAllowed": "Aplicativos disponíveis: {count}",
    "store.catalogLoadFailure": "Falha ao carregar apps permitidos",
    "store.appMeta": "{publisher} | {version} | ID: {id}",
    "store.origin.winget": "Winget",
    "store.origin.chocolatey": "Chocolatey",
    "store.origin.custom": "Custom",
    "store.originTooltip.winget": "Origem: catálogo Winget (Microsoft)",
    "store.originTooltip.chocolatey": "Origem: catálogo Chocolatey",
    "store.originTooltip.custom": "Origem: app customizado (cadastro manual no servidor)",
    "store.installedBadge": "Já instalado",
    "store.installedBadgeTooltip": "A detecção configurada no servidor encontrou este app no inventário deste computador.",
    "store.installedAction": "Já instalado",
    "store.installedActionTitle": "Já instalado — sem comando de desinstalação disponível para este app.",
    "updates.unchecked": "Atualizações não verificadas",
    "updates.checking": "Verificando atualizações pendentes...",
    "updates.clickCheckToList":
      'Clique em "Verificar Atualizações" para listar.',
    "updates.availableCount": "{count} atualização(ões) disponível(is)",
    "updates.foundCount": "{count} atualização(ões) encontrada(s)",
    "updates.nonePending": "Nenhuma atualização pendente",
    "updates.checkError": "Erro ao verificar atualizações",
    "updates.upgrade": "Atualizar",
    "updates.upgradingItem": "Atualizando {id}...",
    "updates.upgradeSuccess": "{id} atualizado com sucesso",
    "updates.upgradeError": "Erro ao atualizar {id}: {error}",
    "updates.batchComplete": "Atualização em lote concluída",
    "updates.upgradingSingle": "Atualizando {name}...",
    "updates.upgradingBatch": "Atualizando {current} de {total}: {name}",
    "updates.upgradingAction": "Atualizando...",
    "updates.queuedAction": "Aguardando...",
    "updates.retry": "Tentar novamente",
    "updates.rowFailed": "Falha: {error}",
    "updates.runSuccessSummary": "Atualização concluída: {succeeded} de {total} pacote(s).",
    "updates.runPartialSummary": "Atualização terminou com falhas: {succeeded} de {total} concluído(s), {failed} com falha(s).",
    "inventory.notLoaded": "Inventário não carregado",
    "inventory.collecting": "Coletando dados de inventário...",
    "inventory.initialLoadingText":
      "Buscando cache local e preparando os dados para exibição.",
    "inventory.hardware": "Hardware",
    "inventory.operatingSystem": "Sistema Operacional",
    "inventory.loggedUsers": "Usuários Logados",
    "inventory.volumes": "Volumes (logical_drives)",
    "inventory.networkInterfaces": "Interfaces de Rede",
    "inventory.printers": "Impressoras",
    "inventory.memoryModules": "Memória (Pentes)",
    "inventory.monitors": "Monitores",
    "inventory.gpu": "GPU",
    "inventory.battery": "Bateria",
    "inventory.bitlocker": "BitLocker",
    "inventory.cpuInfo": "CPU Info",
    "inventory.startupItems": "Startup Items",
    "inventory.refreshStartupItems": "Atualizar startup items",
    "inventory.searchStartupPlaceholder":
      "Pesquisar startup item por nome, path, usuário ou origem",
    "inventory.autoexec": "Autoexec",
    "inventory.installedSoftware": "Softwares Instalados",
    "inventory.refreshSoftware": "Atualizar softwares",
    "inventory.searchSoftwarePlaceholder":
      "Pesquisar software por nome, versão, publisher, origem ou data",
    "inventory.networkConnections": "Conexões de Rede",
    "inventory.listeningPorts": "Portas em Escuta",
    "inventory.openConnections": "Conexões Abertas",
    "inventory.refreshConnections": "Atualizar portas e conexões",
    "inventory.refreshListeningPorts": "Atualizar portas em escuta",
    "inventory.searchConnectionsPlaceholder":
      "Pesquisar por processo, porta, endereço...",
    "inventory.noneSoftwareFound": "Nenhum software encontrado.",
    "inventory.noneStartupFound": "Nenhum startup item encontrado.",
    "inventory.noneListeningPortFound": "Nenhuma porta encontrada.",
    "inventory.noneOpenConnectionFound": "Nenhuma conexao encontrada.",
    "inventory.visibleTotal": "Total visivel: {visible}",
    "inventory.visibleInventoryTotal":
      "Total visivel: {visible} | Total inventario: {total}",
    "inventory.collectingNow": "Coletando inventario...",
    "inventory.collectedAt": "Coletado em {date}",
    "inventory.updated": "Inventário atualizado.",
    "inventory.collectFailed": "Falha ao coletar inventário",
    "inventory.initialCollectFailed":
      "Falha ao coletar os dados iniciais. Clique em Coletar Inventário para tentar novamente.",
    "inventory.exportPdfRunningFeedback": "Exportando inventário em PDF...",
    "inventory.exportPdfRunningStatus": "Exportação PDF em andamento...",
    "inventory.exportNoFile": "Nenhum arquivo retornado do servidor",
    "inventory.exportNoPath": "Falha: nenhum caminho retornado",
    "inventory.exportPdfSuccessFeedback": "PDF exportado: {path}",
    "inventory.exportPdfSuccessStatus": "PDF criado com sucesso em: {path}",
    "inventory.exportPdfError": "Falha ao exportar PDF: {error}",
    "inventory.osqueryInstalled": "osquery: instalado ({path})",
    "inventory.osqueryNotDetected":
      "osquery: não detectado (pacote: {packageId})",
    "inventory.osqueryCheckError": "osquery: erro ao verificar ({error})",
    "inventory.installingOsquery": "Instalando osquery via winget...",
    "inventory.osqueryInstalledFeedback": "Instalação do osquery concluída.",
    "support.title": "Suporte",
    "support.subtitle": "Chamados vinculados a este agente",
    "support.myTickets": "Meus Chamados",
    "support.noTickets": "Nenhum chamado.",
    "support.closeTicketTitle": "Fechar Chamado",
    "support.noRating": "Sem avaliação",
    "support.finalStateOptional": "Estado final (opcional)",
    "support.closeWithDefaultState": "Fechar com estado padrão",
    "support.customFinalStateGuidPlaceholder":
      "GUID do estado final customizado",
    "support.closingCommentOptional": "Comentário de fechamento (opcional)",
    "support.describeAppliedSolution": "Descreva a solução aplicada...",
    "support.comments": "Comentários",
    "support.writeCommentPlaceholder": "Escreva um comentário...",
    "support.openTicketTitle": "Abrir Chamado",
    "support.ticketTitle": "Título *",
    "support.problemSummary": "Resumo do problema",
    "support.select": "Selecione...",
    "support.templateNone": "Sem modelo",
    "support.templateSelectDepartment": "Selecione o departamento primeiro",
    "support.ticketFields": "Dados do chamado",
    "support.ticketAnswers": "Respostas do modelo",
    "support.templateLabel": "Modelo: {name}",
    "support.formatLike": "{label}: informe um valor como {example}",
    "support.formatMismatch": "{label} não corresponde ao formato exigido.",
    "support.minValueHint": "{label}: valor mínimo é {min}",
    "support.maxValueHint": "{label}: valor máximo é {max}",
    "support.templateQuestions": "Perguntas do modelo",
    "support.templateFields": "Campos do departamento",
    "support.yes": "Sim",
    "support.no": "Não",
    "support.fieldRequired": "Preencha os campos obrigatórios: {fields}",
    "support.departmentFormLoading": "Aguarde: ainda carregando os campos do departamento...",
    "support.selectOneOrMore": "Selecione uma ou mais opções",
    "support.currentValue": "(valor atual)",
    "support.commaSeparatedValues": "Separe os valores por vírgula",
    "support.category.hardware": "Hardware",
    "support.category.software": "Software",
    "support.category.network": "Rede",
    "support.category.access": "Acesso / Permissões",
    "support.category.email": "E-mail",
    "support.category.printer": "Impressora",
    "support.category.vpn": "VPN",
    "support.category.other": "Outro",
    "support.priority.low": "Baixa",
    "support.priority.medium": "Média",
    "support.priority.high": "Alta",
    "support.priority.critical": "Crítica",
    "support.descriptionRequired": "Descrição *",
    "support.describeProblemDetails": "Descreva o problema com detalhes...",
    "support.fillTitleDescription": "Preencha título e descrição",
    "support.selectDepartment": "Selecione o departamento responsável pelo atendimento",
    "support.sending": "Enviando...",
    "support.submittingTicket": "Enviando chamado...",
    "support.ticketCreatedSuccess": "Chamado criado com sucesso!",
    "support.ticketCreateError": "Erro ao criar chamado: {error}",
    "support.ticketListLoadError": "Erro ao carregar chamados: {error}",
    "support.staleCache": "Sem conexão com o servidor — modo somente consulta. Exibindo chamados em cache, que podem estar desatualizados.",
    "support.serverOffline": "Sem comunicação com o servidor — modo somente consulta. Abrir chamados e enviar comentários está indisponível.",
    "support.commentOfflineHint": "Sem comunicação com o servidor — não é possível enviar comentários agora.",
    "cache.updatedAt": "Cache de {time}.",
 "support.ticketLoadError": "Erro ao abrir chamado: {error}",
    "support.enterComment": "Digite um comentario",
    "support.commentSent": "Comentario enviado",
    "support.attachFile": "Anexar",
    "support.attachFileHint": "Anexar arquivo (ou cole um print com Ctrl+V)",
    "support.attachScreenshot": "Print da tela",
    "support.attachScreenshotHint": "Print da tela (recorte, setas e marcacoes)",
    "support.attachHint": "Anexe arquivos ou cole um print (Ctrl+V)",
    "support.removeAttachment": "Remover anexo",
    "support.attachmentSending": "enviando",
    "support.viewImage": "Ver imagem",
    "support.attachmentSent": "Anexo enviado: {name}",
    "support.attachmentError": "Falha no anexo {name}: {error}",
    "support.attachmentReadError": "Nao foi possivel ler o arquivo {name}",
    "support.attachmentUploading": "Aguarde o envio dos anexos terminar",
    "support.attachmentScreenshotUnavailable": "Captura de tela indisponivel neste build",
    "support.attachmentScreenshotWrongTarget": "O print chegou depois de você trocar de chamado/tela e foi descartado para não ser anexado no lugar errado. Capture novamente.",
    "support.attachmentNoTicket": "Abra um chamado antes de anexar arquivos",
    "support.attachmentsSent": "Anexos enviados: {count}",
    "support.commentAttachmentTooLarge": "{name} ({size}) excede o limite de anexo de comentario ({limit}). Envie pelo painel de anexos do chamado.",
    "support.commentAttachmentTypeBlocked": "Tipo nao permitido na conversa: {name}. Use o painel de anexos do chamado para outros formatos.",
    "support.commentAttachmentUseRepository": "Arquivos grandes vao para o repositorio do chamado (painel de anexos).",
    "support.newTicketAttachmentTypeBlocked": "Anexo nao enviado: tipo {type} nao permitido ({name}). Ajuste o arquivo ou anexe depois de abrir o chamado.",
    "support.newTicketAttachmentTooLarge": "Anexo nao enviado: {name} ({size}) excede o limite de {limit} do chamado. Anexe uma versao menor.",
    "support.newTicketAttachmentSettingsUnavailable": "Nao foi possivel consultar os limites de anexo do chamado; o envio sera validado pelo servidor.",
    "support.commentAttachmentNoId": "Comentario criado, mas nao foi possivel anexar os arquivos.",
    "support.commentDeleted": "excluido",
    "support.ticketAttachments": "Anexos do chamado",
    "support.attachmentsEmpty": "Nenhum anexo neste chamado.",
    "support.attachmentsOriginRepository": "Repositorio do chamado",
    "support.attachmentsOriginComment": "Conversa",
    "support.saveAttachment": "Salvar",
    "support.saveAs": "Salvar como...",
    "support.saveAsDialogTitle": "Salvar anexo",
    "support.attachmentSaved": "Arquivo salvo em {path}",
    "support.commentSendError": "Erro ao enviar comentario: {error}",
    "support.commentsOffline": "Sem conexão com o servidor — comentários indisponíveis no momento.",
    "support.invalidRating": "Avaliação inválida. Informe de 0 a 5.",
    "support.closing": "Fechando...",
    "support.ticketClosedSuccess": "Chamado fechado com sucesso",
    "support.ticketCloseError": "Erro ao fechar chamado: {error}",
    "support.agentLabel": "Agente: {name}",
    "support.serverNotConfigured":
      "Servidor não configurado. Configure em Debug.",
    "support.noTicketsPrompt":
      'Nenhum chamado no momento. Clique em "+ Novo Chamado" para abrir um.',
    "support.defaultOpenStatus": "Aberto",
    "support.untitledTicket": "(Sem titulo)",
    "support.openedAtShort": "Aberto {date}",
    "support.updatedAt": "Atualizado {date}",
    "support.closedAt": "Fechado {date}",
    "support.ticketOpenedAt": "Aberto em: {date}",
    "support.ratingDisplay": "Avaliacao: {rating}",
    "support.ratedAt": "Avaliado em: {date}",
    "support.ratedBy": "Avaliado por: {name}",
    "support.loadingComments": "Carregando comentários...",
    "support.noComments": "Nenhum comentário.",
    "support.commentLoadError": "Erro ao carregar comentários: {error}",
    "support.user": "Usuário",
    "support.you": "Você",
    "support.supportTeam": "Suporte",
    "support.internal": "Interno",
    "support.closedStatus": "Fechado",
    "support.closedTitle": "Chamado encerrado",
    "support.closedNotice": "Encerrado em {date}. Para comentar, reabra o chamado.",
    "support.closedNoticeNoDate": "Este chamado está encerrado. Para comentar, reabra o chamado.",
    "support.reopenTicket": "Reabrir chamado",
    "support.reopenConfirm": "Reabrir este chamado? A avaliação anterior será descartada.",
    "support.reopening": "Reabrindo...",
    "support.reopenSuccess": "Chamado reaberto",
    "support.reopenError": "Erro ao reabrir chamado: {error}",
    "support.commentsBlocked": "Chamado encerrado: reabra para comentar.",
    "support.rateTitle": "Avalie o atendimento",
    "support.rateHint": "Sua avaliação ajuda a melhorar o suporte.",
    "support.ratingGiven": "Avaliação do atendimento",
    "support.ratingFeedbackPlaceholder": "Deixe um comentário (opcional)",
    "support.submitRating": "Enviar avaliação",
    "support.ratingSending": "Enviando avaliação...",
    "support.ratingSuccess": "Avaliação enviada. Obrigado!",
    "support.ratingError": "Erro ao enviar avaliação: {error}",
    "support.selectRating": "Selecione uma nota de 1 a 5",
    "support.searchPlaceholder": "Buscar por título, categoria ou #ID",
    "support.toggleFilters": "Mostrar/ocultar filtros",
    "support.filterStatus": "Filtrar por situação/status",
    "support.filterPriority": "Filtrar por prioridade",
    "support.filterDefault": "Abertos e aguardando avaliação",
    "support.filterAwaiting": "Aguardando avaliação",
    "support.filterOpenOnly": "Apenas abertos",
    "support.filterClosedOnly": "Fechados",
    "support.filterAll": "Todos",
    "support.filterAllPriorities": "Todas as prioridades",
    "support.clearFilters": "Limpar filtros",
    "support.resultsCount": "{count} chamado(s)",
    "support.noTicketsFiltered": "Nenhum chamado corresponde aos filtros.",
    "support.awaitingRatingBadge": "Aguardando avaliação",
    "knowledge.title": "Base de Conhecimento",
    "knowledge.subtitle": "Artigos de manutenção e troubleshooting de PCs",
    "knowledge.refresh": "Atualizar base de conhecimento",
    "knowledge.searchPlaceholder":
      "Buscar por título, categoria, tag ou conteúdo",
    "knowledge.loadingArticles": "Carregando artigos...",
    "knowledge.article": "Artigo",
    "knowledge.noArticlesFound": "Nenhum artigo encontrado.",
    "knowledge.loadError": "Erro ao carregar base de conhecimento.",
    "knowledge.retry": "Tentar novamente",
    "knowledge.staleCache": "Sem conexão com o servidor — exibindo base de conhecimento em cache (pode estar desatualizada).",
    "knowledge.pagesTitle": "Páginas do artigo",
    "knowledge.imageZoom": "Ampliar imagem",
    "knowledge.imageZoomHint": "Clique para ampliar · roda do mouse = zoom · arraste ou setas = mover · Esc ou duplo clique = fechar",
    "knowledge.imageClose": "Fechar",
    "knowledge.imageUnavailable": "Imagem indisponível no momento.",
    "automation.title": "Automação",
    "automation.subtitle": "Policy sync local e tarefas aplicadas ao agent",
    "automation.includeScriptContent":
      "Incluir conteúdo de script no sync manual",
    "automation.notes": "Observações",
    "automation.noSyncYet": "Nenhum sync executado ainda.",
    "automation.localExecution": "Execução Local",
    "automation.pendingCallbacks": "{count} callbacks pendentes",
    "automation.ackResultMessage":
      "ACK e RESULT são enviados imediatamente quando possível e entram em fila persistente quando o backend estiver indisponível.",
    "automation.resolvedTasks": "Tarefas Resolvidas",
    "automation.zeroTasks": "{count} tarefas",
    "automation.noPolicyLoaded": "Nenhuma policy carregada.",
    "automation.recentExecutions": "Execuções Recentes",
    "automation.zeroExecutions": "{count} execuções",
    "automation.noExecutions": "Nenhuma execução registrada.",
    "automation.awaitingConfig": "Aguardando configuração",
    "automation.synchronized": "Sincronizado",
    "automation.noCommunication": "Sem comunicacao",
    "automation.noChanges": "Sem alteracoes",
    "automation.newOrLocalPolicy": "Policy nova ou local",
    "automation.connection": "Conexao",
    "automation.tasks": "Tasks",
    "automation.pendingCallbacksLabel": "Callbacks pendentes",
    "automation.upToDate": "UpToDate",
    "automation.lastSync": "Último sync",
    "automation.lastAttempt": "Última tentativa",
    "automation.localCache": "Cache local",
    "automation.generatedAt": "Policy gerada em {date}",
    "automation.manualSyncWithScript":
      "Sync manual com conteúdo de script habilitado",
    "automation.lastErrorLine": "Ultimo erro: {error}",
    "automation.noAlerts": "Sem alertas no momento.",
    "automation.noneResolvedTasks": "Nenhuma tarefa resolvida para o agent.",
    "automation.action": "Ação",
    "automation.scope": "Escopo",
    "automation.notifyPrompt": "Notifica usuário (Prompt)",
    "automation.notifyPromptNoDefer": "Notifica usuário (Prompt, sem adiar)",
    "automation.notifyPromptTimeout": "{base} · {seconds}s",
    "automation.notifyToastBefore": "Toast do agent antes de executar",
    "automation.notifyToastAfter": "Toast do agent após a conclusão",
    "automation.notifyNativeToastBefore": "Toast nativo antes de executar",
    "automation.notifyNativeToastAfter": "Toast nativo após a conclusão",
    "automation.updatedAt": "Atualizado em",
    "automation.untitledTask": "Tarefa sem nome",
    "automation.viewLogs": "Ver logs",
    "automation.hideLogs": "Ocultar logs",
    "automation.pendingCallbackChip": "Callback pendente",
    "automation.executionTitle": "Execução",
    "automation.summary": "Resumo",
    "automation.errorLabel": "Erro",
    "automation.start": "Início",
    "automation.end": "Fim",
    "automation.inProgress": "Em andamento",
    "automation.duration": "Duração",
    "automation.loadingState": "Carregando estado da automação...",
    "automation.waitingServerConfig":
      "Automação aguardando configuração de servidor/token.",
    "automation.lastErrorState": "Automacao com ultimo erro registrado.",
    "automation.policyLoadedSuccess": "Policy carregada com sucesso.",
    "automation.policyLoadedLocal":
      "Policy local carregada sem comunicação atual com o backend.",
    "automation.loadFailed": "Falha ao carregar automação: {error}",
    "automation.syncingPolicy": "Sincronizando policy...",
    "automation.syncWarning": "Policy sincronizada com alerta.",
    "automation.syncSuccess": "Policy sincronizada com sucesso.",
    "automation.syncFailed": "Falha no policy sync: {error}",
    "debug.subtitle": "Debug - configuração de conexão com servidor remoto",
    "debug.agentStatusTitle": "Status do Agente",
    "debug.hardwareIdentityTitle": "Identidade de Hardware",
    "debug.connectionSettings": "Configurações de Conexão",
    "debug.apiServer": "Servidor API (HTTP/HTTPS)",
    "debug.authToken": "Token de Autenticação (API)",
    "debug.natsServer": "Servidor NATS (Comandos)",
    "debug.agentId": "Agent ID (NATS)",
    "debug.p2pFirstInstall": "Automação: instalar via P2P-first (teste)",
    "debug.p2pFalseOption": "false (usar Winget CLI)",
    "debug.p2pTrueOption": "true (tentar P2P e fallback Winget)",
    "debug.testResponse": "Resposta do teste de conexão",
    "debug.offlineDisconnected": "Offline / Desconectado",
    "debug.serverLabel": "servidor: {server}",
    "debug.statusLoadError": "Erro ao carregar status: {error}",
    "debug.saving": "Salvando...",
    "debug.savedSuccess": "Configuração salva com sucesso.",
    "debug.saveError": "Erro ao salvar: {error}",
    "debug.testingConnection": "Testando conexão...",
    "debug.connectedSuccess": "Conectado com sucesso.",
    "debug.connectionFailure": "Falha na conexão: {error}",
    "debug.networkToggle": "Disponível na rede",
    "debug.networkToggleHint": "Permite que outras máquinas da rede acessem esta interface",
    "debug.sensorsTitle": "Sensores (monitoramento)",
    "debug.sensorsSubtitle": "Estado do motor de sensores, próxima coleta e últimos resultados coletados neste agente.",
    "debug.sensorsRefresh": "Atualizar",
    "debug.sensorsRunAll": "Coletar todos agora",
    "debug.sensorsResync": "Ressincronizar policy",
    "debug.sensorsAuto": "Atualizar a cada 5 s",
    "debug.sensorsEngineTitle": "Motor de sensores",
    "debug.sensorsEmpty": "Nenhum sensor configurado para este agente.",
    "debug.sensorsNoMeasure": "sem medições registradas",
    "debug.sensorsHistoryTitle": "Últimas coletas",
    "debug.sensorsColName": "Nome",
    "debug.sensorsColKey": "Chave",
    "debug.sensorsColType": "Tipo",
    "debug.sensorsColTarget": "Alvo",
    "debug.sensorsColInterval": "Intervalo",
    "debug.sensorsColNext": "Próxima",
    "debug.sensorsColLast": "Última",
    "debug.sensorsColScript": "Script",
    "debug.sensorsColChannels": "Canais",
    "debug.sensorsColActions": "Ações",
    "debug.sensorsRunNow": "Coletar agora",
    "debug.sensorsDetails": "Detalhes",
    "debug.sensorsDetailsHide": "Ocultar",
    "debug.sensorsScriptNotCached": "script não em cache",
    "debug.sensorsResyncHint": "use \"Ressincronizar policy\"",
    "debug.sensorsOverdue": "atrasado",
    "debug.sensorsChannelPrimary": "principal",
    "debug.sensorsDetailChannels": "Canais declarados",
    "debug.sensorsDetailLastResults": "Últimos resultados",
    "debug.sensorsDetailDeclared": "Declarado",
    "debug.sensorsNoResults": "Nenhuma coleta registrada na janela atual.",
    "debug.sensorsHistoryChannels": "canais",
    "debug.sensorsEngineFingerprint": "Fingerprint da policy",
    "debug.sensorsEngineLastSync": "Último sync",
    "debug.sensorsEngineBackoff": "Backoff",
    "debug.sensorsEngineBackoffOn": "ativo até",
    "debug.sensorsEngineBackoffOff": "inativo",
    "debug.sensorsEngineDisabled": "Motor desabilitado",
    "debug.sensorsEnginePolicyLoaded": "Policy carregada",
    "debug.sensorsEngineInFlight": "Coleta em andamento",
    "debug.sensorsEngineConcurrency": "Concorrência",
    "debug.sensorsEngineTick": "Cadência",
    "debug.sensorsEngineLastError": "Último erro do motor",
    "debug.sensorsEnginePending": "Amostras pendentes",
    "debug.sensorsEngineOldestPending": "Pendente mais antiga",
    "debug.sensorsEngineLastFlush": "Último envio",
    "debug.sensorsEngineFlushBackoff": "Backoff de envio",
    "debug.sensorsEnginePruned": "Podadas (retenção)",
    "debug.sensorsEngineFlush": "Flush",
    "debug.sensorsEngineDefault": "Intervalo padrão",
    "debug.sensorsCountLabel": "{count} sensor(es) carregado(s)",
    "debug.sensorsEmptyTitle": "Nenhum sensor para exibir",
    "debug.sensorsEmptyHintLoaded": "O servidor não declarou sensores para este agente. Use {action} para forçar uma coleta.",
    "debug.sensorsEmptyHintUnloaded": "A policy ainda não foi carregada pelo motor. Use {action} para buscar a lista no servidor.",
    "debug.sensorsRunNowHint": "Agendar uma coleta imediata deste sensor",
    "debug.sensorsDetailsHint": "Mostrar ou ocultar os detalhes deste sensor",
    "debug.sensorsHistoryWhen": "Quando",
    "debug.sensorsHistoryDuration": "Duração",
    "debug.sensorsColError": "Erro",
    "debug.sensorsHistoryTotal": "{count} coleta(s) na janela atual",
    "debug.sensorsApiUnavailable": "API do agente indisponível para sensores.",
    "debug.sensorsStatusLoaded": "Sensores carregados: {count}.",
    "debug.sensorsStatusFlushBackoff": "Envio offline em backoff; amostras preservadas localmente.",
    "debug.sensorsStatusEmpty": "Nenhum sensor configurado.",
    "debug.sensorsStatusError": "Erro ao carregar sensores: {error}",
    "debug.sensorsStatusEngineError": "Motor de sensores com erro: {error}",
    "debug.sensorsStatusDisabled": "Motor de sensores desabilitado — nenhuma coleta será agendada.",
    "debug.sensorsStatusBackoff": "Motor em backoff — coletas suspensas temporariamente.",
    "debug.sensorsRunning": "Agendando coleta...",
    "debug.sensorsRunScheduled": "Coleta agendada: {message}",
    "debug.sensorsRunError": "Falha ao agendar coleta: {error}",
    "debug.sensorsResyncing": "Ressincronizando policy...",
    "debug.sensorsResyncScheduled": "Ressincronização agendada: {message}",
    "debug.sensorsResyncError": "Falha ao ressincronizar policy: {error}",
    "chat.subtitle":
      "Chat IA - converse com a IA para gerenciar seu computador",
    "chat.offlineBanner":
      "Sem comunicação com o servidor — o chat está indisponível até a conexão voltar.",
    // Avisos específicos por canal (apiReachable/transport do evento de
    // conectividade): dizer QUAL lado caiu ajuda o suporte a agir.
    "chat.offlineBannerApi":
      "Servidor de gestão inacessível (API fora do ar) — o chat volta assim que a comunicação for restabelecida.",
    "chat.offlineBannerTransport":
      "Sem conexão com o servidor (transporte) — o chat volta assim que a conexão for restabelecida.",
    "chat.sendOfflineHint": "Sem comunicação com o servidor — a mensagem pode não ser respondida.",
    "chat.memories": "Memórias",
    "chat.apiServerOptional": "Servidor API (opcional)",
    "chat.agentTokenOptional": "Token do Agente (opcional)",
    "chat.modelCompatibility": "Modelo (compatibilidade)",
    "chat.maxTokensOptional": "Max Tokens (opcional)",
    "chat.assistantInstructionsOptional": "Instruções do Assistente (Opcional)",
    "chat.systemPromptPlaceholder":
      "Ex.: Responda com foco em inventário corporativo e sempre cite riscos antes de executar ações.",
    "chat.configUsesDebugFallback":
      "Se endpoint/token ficarem vazios, o chat usa automaticamente apiScheme/apiServer/authToken da aba Debug.",
    "chat.notifyPreview": "Mostrar prévia do conteúdo nas notificações",
    "chat.notifyPreviewHint":
      "Quando desligado, a notificação apenas avisa que há novidade no chat (resposta ou pergunta), sem exibir o conteúdo na tela de bloqueio.",
    "chat.inputPlaceholder":
      "Digite sua mensagem... (Enter para enviar, Shift+Enter para nova linha)",
    "chat.screenshot": "Capturar tela",
    "chat.screenshotHint": "Tirar print da tela, de uma área ou de uma janela",
    "chat.screenshotAttached": "Print anexado — será enviado com a próxima mensagem",
    "chat.screenshotRemove": "Remover anexo",
    "chat.screenshotLimit": "Sem limite de prints por mensagem — todos são enviados",
    "chat.onlyImages": "Só é possível colar imagens no chat (outros arquivos ainda não são aceitos)",
    "chat.pasteImageFailed": "Não foi possível ler a imagem colada",
    "chat.screenshotAttachmentTypeBlocked":
      "Este tipo de imagem não está permitido nas configurações de anexos do servidor",
    "chat.screenshotAttachmentTooLarge":
      "Imagem acima do limite de anexos do chat ({limit}) — tamanho: {size}",
    "chat.screenshotAttachmentsDisabled":
      "Anexos de imagem estão desabilitados nas configurações de anexos do servidor",
    "chat.a2uiJsonToggle": "JSON da interface (clique para exibir)",
    "chat.a2uiUnsupported": "⚠ Componente não suportado por esta versão do aplicativo: {components}",
    "chat.a2uiIncomplete":
      "A interface interativa não foi concluída — a resposta foi interrompida antes de enviar os componentes. Peça para a IA gerar novamente.",
    "chat.a2uiRenderFailed": "Não foi possível exibir a interface interativa gerada.",
    "chat.a2uiIncompleteDetail":
      "A interface interativa não foi concluída (surface: {surfaces}) — a resposta veio sem os componentes. Peça para a IA gerar novamente.",
    "screenshot.overlayHint": "Arraste para selecionar a área ou clique numa janela; a roda do mouse dá zoom e o botão do meio move o print",
    "screenshot.overlayWindowsHint": "W lista as janelas abertas",
    "screenshot.annotRect": "Retângulo",
    "screenshot.annotCircle": "Círculo/elipse",
    "screenshot.annotMagnify": "Lupa (arraste sobre a área pequena para ampliar)",
    "screenshot.annotArrow": "Seta",
    "screenshot.annotPen": "Caneta",
    "screenshot.annotMarker": "Marca-texto",
    "screenshot.annotText": "Texto",
    "screenshot.annotUndo": "Desfazer (Ctrl+Z)",
    "screenshot.annotRedo": "Refazer (Ctrl+Y)",
    "screenshot.annotClear": "Limpar anotações",
    "screenshot.annotReselect": "Refazer seleção",
    "screenshot.annotConfirm": "Confirmar captura",
    "screenshot.annotCancel": "Cancelar captura",
    "screenshot.zoomIn": "Aumentar zoom (roda do mouse ou +)",
    "screenshot.zoomOut": "Diminuir zoom (roda do mouse ou -)",
    "screenshot.zoomFit": "Ajustar à tela (0)",
    "screenshot.zoomArea": "Ampliar a área selecionada na tela",
    "screenshot.zoomHint": "Zoom: roda do mouse ou + / - · mover: botão do meio, Shift+roda ou setas",
    "screenshot.annotDrag": "Arraste para mover a barra",
    "screenshot.widthThin": "Traço fino",
    "screenshot.widthMedium": "Traço médio",
    "screenshot.widthThick": "Traço grosso",
    "screenshot.hideAgentWindow": "Ocultar a janela do agent durante a captura (não sai no print)",
    "screenshot.imageFormat": "Formato da imagem",
    "screenshot.imageFormatAuto": "Automático — PNG lossless (compatível)",
    "screenshot.imageFormatWebp": "WebP lossless (arquivo menor; confirme se o provedor de visão aceita)",
    "screenshot.imageFormatPng": "PNG (máxima compatibilidade)",
    "screenshot.annotLine": "Linha reta",
    "screenshot.annotBlur": "Desfocar (arraste sobre a área)",
    "screenshot.annotColorCustom": "Cor personalizada (abre a paleta)",
    "screenshot.annotStep": "Numeração de passos (clique para numerar)",
    "screenshot.annotEraser": "Borracha (clique sobre uma marca)",
    "screenshot.copy": "Copiar imagem",
    "screenshot.copied": "Imagem copiada para a área de transferência",
    "screenshot.copyFailed": "Falha ao copiar a imagem",
    "screenshot.imageExpired": "A imagem completa não está mais em memória; capture novamente para vê-la em tamanho maior.",
    "screenshot.fullBlocked": "A captura de tela inteira está desabilitada pela política de privacidade — selecione uma janela.",
    "screenshot.windowRequired": "A política exige capturar uma janela específica — clique na janela desejada.",
    "screenshot.llmHint": "A IA pediu esta captura ({reason}) — selecione a área ou janela",
    "screenshot.full": "Tela inteira",
    "screenshot.window": "Janela em foco",
    "screenshot.cancel": "Cancelar",
    "screenshot.capturing": "Capturando a tela...",
    "screenshot.failed": "Falha na captura de tela",
    "screenshot.unavailable": "Captura de tela indisponível neste build",
    "screenshot.overlayImageFailed": "Não foi possível exibir a tela capturada. Tente novamente.",
    "screenshot.annotComposeFailed": "Falha ao compor as anotações: {error}",
    "screenshot.prepareTimeout": "A captura de tela não respondeu. Tente novamente.",
    "screenshot.noWindow": "Nenhuma janela elegível para capturar",
    "screenshot.llmCaptured": "Print capturado a pedido da IA",
    "screenshot.capturedNow": "Print capturado",
    "screenshot.privacyButton": "Privacidade",
    "screenshot.privacyTitle": "Privacidade da captura de tela",
    "screenshot.consentLabel": "Autorização da IA",
    "screenshot.consentPerCapture": "A IA pede sua autorização a cada captura",
    "screenshot.consentDisabled": "Pedidos de captura da IA desabilitados",
    "screenshot.allowAiCapture": "Permitir que a IA solicite capturas de tela",
    "screenshot.perCaptureHint": "A autorização é pedida individualmente em cada captura — não existe permissão permanente.",
    "screenshot.allowSessionCapture": "Permitir sempre (a IA não pede autorização de novo)",
    "screenshot.sessionHint": "Vale até você desmarcar (ou clicar em \"Voltar ao padrão\") e sobrevive a reinício/atualização do agente. Blocklist, cota e auditoria continuam valendo.",
    "screenshot.consentSession": "A IA está autorizada a capturar sem pedir (permissão permanente)",
    "screenshot.viewLarger": "Clique para ver em tamanho maior",
    "screenshot.usage": "Capturas usadas: {used} de {max} a cada {minutes} min",
    "screenshot.blockedLabel": "Processos bloqueados (um por linha, aceita trecho do nome)",
    "screenshot.blockedPlaceholder": "ex.: keepass | bitwarden | 1password",
    "screenshot.allowFullScreen": "Permitir que a IA capture a tela inteira",
    "screenshot.requireWindow": "Exigir que a IA capture uma janela específica",
    "screenshot.maxCaptures": "Máx. capturas",
    "screenshot.windowMinutes": "Janela (min)",
    "screenshot.savePolicy": "Salvar política",
    "screenshot.policySaved": "Política de captura salva",
    "screenshot.resetPolicy": "Voltar ao padrão",
    "screenshot.resetPolicyConfirm": "Voltar a política de captura aos padrões? A permissão permanente de captura será revogada e os pedidos de captura da IA voltam a ficar HABILITADOS.",
    "screenshot.policyReset": "Política de captura restaurada ao padrão",
    "screenshot.loadFailed": "Falha ao carregar privacidade: {error}",
    "screenshot.saveFailed": "Falha ao salvar política: {error}",
    "screenshot.resetFailed": "Falha ao restaurar o padrão: {error}",
    "screenshot.auditTitle": "Últimas capturas (auditoria)",
    "screenshot.auditEmpty": "Nenhuma captura registrada ainda.",
    "screenshot.auditByLlm": "IA",
    "screenshot.auditGranted": "autorizada",
    "screenshot.auditGrantedSession": "autorizada (permitir sempre)",
    "screenshot.auditDenied": "negada",
    "screenshot.auditCancelled": "cancelada",
    "screenshot.auditManual": "usuário",
    "screenshot.annotSpotlight": "Realce (escurece o entorno da área arrastada)",
    "screenshot.saveFile": "Salvar print em arquivo (Ctrl+S)",
    "screenshot.copyPath": "Copiar caminho do arquivo salvo",
    "screenshot.copyPathEmpty": "Salve o print em arquivo antes de copiar o caminho",
    "screenshot.pathCopied": "Caminho copiado: {path}",
    "screenshot.copyPathFailed": "Não foi possível copiar o caminho do arquivo",
    "screenshot.saveUnavailable": "Salvar print indisponível neste build",
    "screenshot.saveFileFailed": "Falha ao salvar o print: {error}",
    "screenshot.savedTo": "Print salvo em {path}",
    "screenshot.evidenceMode": "Modo evidência (marca d'água com data/hora, host e SHA-256)",
    "screenshot.evidencePreparing": "Montando o bloco de evidência...",
    "screenshot.evidenceOff": "Modo evidência desativado",
    "screenshot.evidenceOn": "Modo evidência ativo (SHA-256 {sha}…)",
    "screenshot.evidenceNoHash": "O hash SHA-256 não pôde ser obtido neste build; o print sai com data/hora e host",
    "screenshot.evidenceCaptured": "Print em modo evidência",
    "screenshot.evidenceWhen": "Data/hora (UTC)",
    "screenshot.evidenceHost": "Host",
    "screenshot.evidenceSha": "SHA-256",
    "screenshot.evidenceShaUnavailable": "indisponível",
    "screenshot.evidenceSize": "Dimensões",
    "screenshot.evidenceBadge": "EVIDÊNCIA",
    "screenshot.shortcuts": "R retângulo · C círculo · S realce · A seta · L linha · P caneta · M marca-texto · B desfoque · Z lupa · N passo · T texto · E borracha · Shift forma/ângulo · 1–4 cores · W janelas · Ctrl+C copiar · Ctrl+S salvar · Ctrl+Z/Y desfazer/refazer · Esc cancelar",
    "screenshot.windowPickerTitle": "Escolher janela para capturar",
    "screenshot.windowSearch": "Buscar janela...",
    "screenshot.windowSearchEmpty": "Nenhuma janela encontrada",
    "screenshot.windowUntitled": "(sem título)",
    "screenshot.menuLabel": "Mais opções de captura (atraso, rolagem e galeria)",
    "screenshot.menuCaptureNow": "Capturar agora",
    "screenshot.delay3": "Capturar em 3 segundos",
    "screenshot.delay5": "Capturar em 5 segundos",
    "screenshot.delay10": "Capturar em 10 segundos",
    "screenshot.delayHint": "Captura em {seconds}s — Esc cancela",
    "screenshot.delayCancel": "Cancelar",
    "screenshot.scrollingCapture": "Captura longa (rolagem)",
    "screenshot.scrollingPreparing": "Capturando a rolagem da janela...",
    "screenshot.scrollingUnavailable": "Captura de rolagem indisponível neste build",
    "screenshot.scrollingFailed": "Falha na captura de rolagem",
    "screenshot.scrollingTruncated": "A captura longa atingiu o limite de rolagens e pode estar incompleta",
    "screenshot.scrollingLabel": "captura longa ({scrolls} rolagens)",
    "screenshot.ocrAction": "Extrair texto (OCR)",
    "screenshot.ocrRunning": "Extraindo texto do print...",
    "screenshot.ocrUnavailable": "OCR indisponível neste build",
    "screenshot.ocrEngineUnavailable": "O mecanismo de OCR do Windows não está disponível (instale o pacote de idioma de OCR)",
    "screenshot.ocrEmpty": "Nenhum texto reconhecido neste print",
    "screenshot.ocrFailed": "Falha ao extrair texto: {error}",
    "screenshot.ocrCopy": "Copiar texto",
    "screenshot.ocrCopied": "Texto copiado",
    "screenshot.ocrCopyFailed": "Não foi possível copiar o texto",
    "screenshot.galleryButton": "Últimas capturas",
    "screenshot.galleryTitle": "Últimas capturas",
    "screenshot.galleryEmpty": "Nenhuma captura salva na galeria ainda.",
    "screenshot.galleryLimit": "A galeria guarda no máximo {max} capturas.",
    "screenshot.galleryShowing": "Mostrando {shown} de {total} capturas (as demais continuam guardadas).",
    "screenshot.galleryFolder": "Copiar pasta da galeria",
    "screenshot.galleryDisabled": "A galeria de capturas está desativada na política",
    "screenshot.galleryReattach": "Reanexar",
    "screenshot.gallerySaveAs": "Salvar como",
    "screenshot.galleryDelete": "Excluir",
    "screenshot.galleryDeleteConfirm": "Excluir esta captura do disco e da galeria?",
    "screenshot.galleryDeleted": "Captura excluída",
    "screenshot.galleryDeleteFailed": "Falha ao excluir a captura: {error}",
    "screenshot.galleryReadFailed": "Não foi possível ler o arquivo da captura",
    "screenshot.galleryStorageFull": "Não foi possível gravar a galeria: o armazenamento local está cheio",
    "screenshot.galleryTrimmed": "Armazenamento local cheio: a galeria guardou apenas as {count} capturas mais recentes",
    "chat.queuedTag": "na fila",
    "chat.queueFull": "Fila cheia (max. {max}). Aguarde a resposta atual.",
    "chat.questionCancelled": "Pergunta cancelada — o processamento do chat foi interrompido.",
    "chat.answerTag": "sua resposta",
    "chat.waitingAnswer": "Aguardando sua resposta...",
    "chat.questionDockBadge": "Aguardando sua resposta",
    "chat.questionDockHint":
      "Responda no painel abaixo — escolha uma opção ou digite livremente.",
    "chat.questionDockPlaceholder": "Ou digite sua própria resposta...",
    "chat.logsTitle": "Logs do Chat IA",
    "chat.localMemories": "Memórias Locais",
    "chat.noMemoryFound": "Nenhuma memória encontrada.",
    "chat.stopping": "Parando...",
    "chat.thinking": "Pensando...",
    "chat.responseInterrupted": "_Resposta interrompida pelo usuário._",
    "chat.a2uiInterrupted":
      "_A interface interativa ficou incompleta (a resposta foi interrompida)._",
    "chat.a2uiNotShown":
      "_A interface interativa desta resposta não pôde ser exibida._",
    "chat.timeout": "_Tempo limite da resposta excedido. Tente novamente._",
    "chat.streamSlow": "_A resposta está demorando mais que o esperado. Você pode aguardar ou clicar em Parar._",
    "chat.activity.connecting": "Um instante…",
    "chat.activity.model": "Analisando sua solicitação…",
    "chat.activity.planning": "Planejando a ação…",
    "chat.activity.executingOne": "Executando: {tool}…",
    "chat.activity.executingMany": "Executando {count} ferramentas…",
    "chat.activity.composing": "Concluindo a ação solicitada…",
    "chat.activity.composingStep": "Compondo a resposta…",
    "chat.activity.rescue": "Reconectando — reenviando resultados das ferramentas…",
    "chat.activity.fallback": "Alternando para resposta padrão…",
    "chat.activity.round": "Etapa {round} de {max}",
    "chat.activity.roundOnly": "Etapa {round}",
    "chat.activity.executingStep": "{tool} ({done} de {total})…",
    "chat.errorUnknown": "Erro: {error}",
    "chat.maxTokensValidation": "Max Tokens deve ser 0 ou maior",
    "chat.configSavedSuccess": "Configuração de IA salva com sucesso",
    "chat.configSaveError": "Erro ao salvar configuração: {error}",
    "chat.configTesting": "Testando configuração de IA...",
    "chat.configTestSuccess": "Teste concluído com sucesso{suffix}",
    "chat.configTestFailure": "Falha no teste da configuração: {error}",
    "chat.toolsLoadError": "Erro ao carregar ferramentas",
    "chat.noLogsYet": "(sem logs de chat ainda)",
    "chat.logsLoadError": "Erro ao carregar logs: {error}",
    "chat.updatedAt": "(atualizado: {date})",
    "chat.memoriesLoadError": "Erro ao carregar memorias: {error}",
    "chat.memoryDeleteError": "Erro ao excluir memorias: {error}",
    "chat.cleared": "Chat limpo",
    "chat.clearError": "Erro: {error}",
    "chat.invalidInternalLink": "Link interno inválido: {url}",
    "chat.openTicketError": "Não foi possível abrir o chamado: {error}",
    "chat.openKnowledgeArticleError": "Não foi possível abrir o artigo na Base de Conhecimento.",
    "action.delete": "Excluir",
    "p2p.nativeSubtitle":
      "P2P nativo: descoberta, distribuicao hibrida e cache temporario",
    "p2p.status": "Status",
    "p2p.transfers": "Transferencias em Andamento",
    "p2p.openFolder": "Abrir pasta de downloads P2P",
    "p2p.artifactsLocal": "Artifacts Locais",
    "p2p.peersDiscovered": "Peers Descobertos",
    "p2p.configuration": "Configuracao P2P",
    "p2p.audit": "Auditoria",
    "p2p.selectFileToPublish": "Selecionar Arquivo para Publicar",
    "p2p.deleteAll": "Apagar Todos",
    "p2p.artifact": "Artifact",
    "p2p.size": "Tamanho",
    "p2p.checksum": "Checksum",
    "p2p.agent": "Agent",
    "p2p.address": "Endereco",
    "p2p.sourceSlash": "Origem",
    "p2p.actions": "Acoes",
    "p2p.viewArtifacts": "Ver artifacts deste peer",
    "p2p.noPeers": "Nenhum peer descoberto.",
    "p2p.noArtifacts": "Nenhum artifact local.",
    "p2p.noAudit": "Nenhuma atividade registrada.",
    "p2p.artifactsAvailable": "Artifacts disponiveis neste peer",
    "p2p.pull": "Puxar",
    "p2p.save": "Salvar",
    "p2p.refresh": "Atualizar",
    "p2p.cleanCache": "Limpar Cache",
    "p2p.cleanAll": "Limpar Tudo",
    "p2p.scanPeers": "Pesquisar peers na rede novamente",
    "p2p.active": "Ativo",
    "p2p.discovery": "Discovery",
    "p2p.ttl": "TTL (horas)",
    "p2p.seedPercent": "Seed %",
    "p2p.minSeeds": "Min seeds",
    "p2p.tokenMinutes": "Token (min)",
    "p2p.sharedSecret": "Shared Secret (opcional)",
    "p2p.sharedSecretHint": "habilita autenticacao do endpoint /p2p/replicate",
    "p2p.auditAllActions": "Todas as acoes",
    "p2p.auditAllPeers": "Todos os peers",
    "p2p.auditAllStatus": "Todos os status",
    "p2p.auditSuccess": "sucesso",
    "p2p.auditError": "erro",
    "p2p.loadingData": "Carregando dados P2P...",
    "p2p.loadError": "Falha ao carregar dados P2P: {error}",
    "psadt.title": "Debug — Notificações Nativas",
    "psadt.subtitle":
        "Teste das ferramentas nativas do agente: cartões, toasts, progresso, preflight e PowerShell.",
    "psadt.refreshState": "Atualizar Estado",
    "psadt.currentState": "Estado Atual",
    "psadt.moduleTitle": "Modulo PSADT",
    "psadt.desiredVersion": "Versao desejada",
    "psadt.source": "Fonte",
    "psadt.checkModule": "Verificar Modulo",
    "psadt.installModule": "Instalar Modulo",
    "psadt.themePreview": "Tema de Preview",
    "psadt.notificationTitle": "Titulo",
    "psadt.message": "Mensagem",
    "psadt.severity": "Gravidade",
    "psadt.mode": "Modo",
    "psadt.layout": "Layout",
    "psadt.emitNotification": "Emitir Notificacao",
    "psadt.close": "Fechar",
    "psadt.previewHistory": "Historico de Preview",
    "ztc.subtitle":
      "Zero-Touch: agentes sem credenciais sao provisionados via rede P2P",
    "ztc.description":
      "Agentes instalados sem credenciais pre-definidas, aguardam provisionamento via rede P2P. O agente que possui credenciais pre-definidas atua como 'Provisioner' e distribui as credenciais para os agentes sem credenciais. O Provisioner deve estar online e conectado ao servidor para que o provisionamento ocorra. Os novos agentes provisionados recebem as credenciais e devem ser autorizados no servidor para que possam se conectar e operar normalmente.",
    "ztc.recentEvents": "Eventos recentes de provisionamento",
    "ztc.noEvents": "Nenhum evento de provisionamento Zero-Touch registrado.",
    "ztc.loading": "Carregando dados de provisionamento Zero-Touch...",
  },
  "en-us": {
    "app.serviceVersionMismatch": "UI and service are on different versions (UI {ui} · service {service}). Run the installer to update both.",
    "app.name": "Discovery",
    "action.collapseMenu": "Collapse menu",
    "action.maximizeRestore": "Maximize or restore",
    "action.closeToTray": "Close to tray",
    "action.toggleTheme": "Toggle theme",
    "action.refresh": "Refresh",
    "action.refreshList": "Refresh List",
    "action.refreshStatus": "Refresh Status",
    "action.reloadCatalog": "Refresh",
    "action.home": "Home",
    "action.checkUpdates": "Check Updates",
    "action.checkAgentUpdate": "Check Agent Update",
    "action.installUpdateNow": "Update now",
    "action.upgradeSelected": "Upgrade Selected",
    "action.selectAll": "Select all",
    "action.previous": "Previous",
    "action.next": "Next",
    "action.close": "Close",
    "action.install": "Install",
    "action.reinstall": "Reinstall",
    "action.remove": "Remove",
    "action.update": "Update",
    "action.send": "Send",
    "action.stop": "Stop",
    "action.clear": "Clear",
    "action.clearChat": "Clear Chat",
    "action.openFullscreen": "Open full screen",
    "action.viewTools": "View Tools",
    "action.testConfiguration": "Test Configuration",
    "action.saveConfiguration": "Save Configuration",
    "action.testConnection": "Test Connection",
    "action.goToP2P": "Go to P2P",
    "action.goToPSADT": "Go to Notifications",
    "action.collectInventory": "Collect Inventory",
    "action.refreshPolicy": "Refresh Policy",
    "action.newTicket": "+ New Ticket",
    "action.newTicketTooltip": "New Ticket",
    "action.sendTicket": "Submit Ticket",
    "action.sendComment": "Send Comment",
    "action.closeTicket": "Close Ticket",
    "action.back": "Back",
    "action.backToForm": "Back to form",
    "action.openP2PDebug": "Open P2P Debug",
    "action.p2pRescanPeers": "Scan peers",
    "tab.status": "Status",
    "tab.store": "Store",
    "tab.updates": "Updates",
    "tab.files": "Files",
    "tab.inventory": "Inventory",
    "tab.logs": "Logs",
    "tab.chat": "AI Chat",
    "tab.support": "Support",
    "tab.knowledge": "Knowledge Base",
    "tab.supportChat": "Live Support",
    "tab.automation": "Automation",
    "tab.debug": "Debug",
    "tab.sensors": "Sensors",
    "tab.psadt": "Notifications",
    "tab.p2p": "P2P",
    "tab.zeroTouchConfig": "Zero-Touch",
    "theme.dark": "Dark theme",
    "theme.light": "Light theme",
    "theme.modeSystem": "Theme: follow system (click to switch)",
    "theme.modeLight": "Theme: light (click to switch)",
    "theme.modeDark": "Theme: dark (click to switch)",
    "topbar.service": "Runtime",
    "topbar.serviceHealthTitle": "Local runtime status (tray icon)",
    "window.meta.pc": "PC",
    "window.meta.server": "Server",
    "window.meta.connection": "Connection",
    "common.loading": "Loading...",
    "common.loadingStatus": "Loading status...",
    "common.verifying": "Checking...",
    "common.awaiting": "Waiting...",
    "common.online": "Online",
    "common.offline": "Offline",
    "common.degraded": "Degraded",
    "common.unavailable": "Unavailable",
    "common.disabled": "Disabled",
    "common.idle": "Idle",
    "common.healthy": "Healthy",
    "common.noAdditionalInfo": "No additional information.",
    "common.noOutput": "(no output)",
    "common.unknown": "Unknown",
    "common.notAvailable": "N/A",
    "common.error": "Error",
    "common.yes": "Yes",
    "common.no": "No",
    "pagination.pageOne": "Page 1",
    "pagination.page": "Page {page} of {total}",
    "field.name": "Name",
    "field.type": "Type",
    "field.source": "Source",
    "field.status": "Status",
    "field.user": "User",
    "field.version": "Version",
    "field.publisher": "Publisher",
    "field.installId": "Install ID",
    "field.serial": "Serial",
    "field.installSource": "Install Source",
    "field.installDate": "Install Date",
    "field.origin": "Origin",
    "field.action": "Action",
    "field.currentVersion": "Current Version",
    "field.availableVersion": "Available Version",
    "field.category": "Category",
    "field.department": "Department",
    "field.template": "Ticket template",
    "field.priority": "Priority",
    "field.description": "Description",
    "field.rating": "Rating",
    "field.process": "Process",
    "field.protocol": "Protocol",
    "field.address": "Address",
    "field.port": "Port",
    "field.local": "Local",
    "field.remote": "Remote",
    "field.id": "ID",
    "field.path": "Path",
    "field.args": "Args",
    "field.family": "Family",
    "field.os": "OS",
    "field.osVersion": "Version",
    "field.osBuildPlatform": "Build and platform",
    "field.components": "Components",
    "field.problems": "Problems",
    "field.realtime": "Realtime",
    "field.connectedAgents": "Connected P2P Agents",
    "field.lastInventory": "Last Inventory",
    "field.serverPong": "Last server pong",
    "field.nonCriticalTraffic": "Non-critical traffic",
    "field.nonCriticalUntil": "Deferred until",
    "field.buildDate": "Build date",
    "field.commit": "Commit",
    "field.lastCheck": "Last Check",
    "field.updateState": "State",
    "field.lastUpdateCheck": "Last check",
    "field.pendingVersion": "Pending version",
    "field.osEdition": "Edition",
    "field.provisionedAgents": "Provisioned agents (Zero Touch)",
    "field.p2pBytes": "P2P bytes (up / down)",
    "field.p2pActive": "P2P active",
    "field.realtimeMessage": "Message",
    "logs.empty": "(no logs)",
    "logs.emptyOrigin": "(no logs for the selected source)",
    "logs.cleared": "Logs cleared",
    "logs.clearError": "Failed to clear logs: {error}",
    "logs.subtitle": "Log terminal",
    "logs.filterByOrigin": "Filter logs by origin",
    "logs.origin.all": "All",
    "logs.origin.other": "Other",
    "provisioning.title": "Agent awaiting provisioning",
    "provisioning.message":
      "This agent is waiting for provisioning by the IT or support team.",
    "provisioning.footnote":
      "If this message persists, contact the IT or support team.",
    "provisioning.approval.title": "Awaiting approval for integration",
    "provisioning.approval.message":
      "Device provisioned, awaiting IT approval to integrate with the server.",
    "provisioning.approval.footnote":
      "Integration will be enabled automatically after approval. If this message persists, contact the IT team.",
    "serverAuth.pending.message":
      "The agent has already received its communication token, but this device has not been authorized on the server yet. Until the authorization is granted, server-backed areas (Store, Support, Knowledge Base) stay unavailable — this message replaces the API errors.",
    "serverAuth.pending.store":
      "The app store will load automatically as soon as the server authorizes this device.",
    "serverAuth.pending.tickets":
      "Tickets will load automatically as soon as the server authorizes this device.",
    "serverAuth.pending.knowledge":
      "Articles will load automatically as soon as the server authorizes this device.",
    "provisioning.completed": "Provisioning completed. Interface unlocked.",
    "provisioning.approved.toast": "Configuration received — agent integrated with the server.",
    "provisioning.refresh": "Check again",
    "files.title": "Files",
    "files.subtitle": "Files and installers made available to this device (Global → Client → Site).",
    "files.searchPlaceholder": "Search by name, file, folder, or description...",
    "files.searchLabel": "Search file",
    "files.clearSearch": "Clear search",
    "files.scopeFilterLabel": "Filter by scope",
    "files.scopeAll": "All scopes",
    "files.scopeGlobal": "Global",
    "files.scopeClient": "Client",
    "files.scopeSite": "Site",
    "files.sortLegend": "Sort files",
    "files.sortNameAsc": "Name (A–Z)",
    "files.sortSizeDesc": "Largest size",
    "files.sortSizeAsc": "Smallest size",
    "files.sortNameShort": "A–Z",
    "files.sortSizeDescShort": "Largest",
    "files.sortSizeAscShort": "Smallest",
    "files.viewModeLegend": "View mode",
    "files.viewModeList": "List",
    "files.viewModeGrid": "Grid",
    "files.breadcrumbLabel": "Folder navigation",
    "files.home": "Home",
    "files.folderCountOne": "1 file",
    "files.folderCountMany": "{count} files",
    "files.openFolderAria": "Open folder {name} ({countLabel})",
    "files.loading": "Loading files...",
    "files.loadError": "Error loading files: {error}",
    "files.retry": "Try again",
    "files.emptyAll": "No files available for this device.",
    "files.emptySearch": "No files match your search.",
    "files.emptyFolder": "No files in this folder.",
    "files.clearFilters": "Clear filters",
    "files.goHome": "Go to home",
    "files.saveAs": "Save as",
    "files.saveAsAria": "Save {name} as",
    "files.downloadingBtn": "Downloading...",
    "files.preparingDownload": "Preparing download...",
    "files.downloadingProgress": "Downloading: {pct}% ({written}{total})",
    "files.cancelDownload": "Cancel",
    "files.cancellingDownload": "Cancelling...",
    "files.downloadDoneVerified": "✓ Completed and verified (SHA-256)",
    "files.downloadDone": "✓ Download completed",
    "files.downloadDoneShort": "✓ Saved",
    "files.downloadFailed": "Failed: {error}",
    "files.downloadDoneToast": "Download completed: {name}",
    "files.downloadErrorStatus": "Download error for {name}: {error}",
    "files.openFolder": "Open folder",
    "files.openFolderError": "Could not open folder: {error}",
    "files.dismissStatus": "Dismiss notice",
    "files.originFolderTitle": "Origin folder",
    "files.goToFolderAria": "Open folder {folder}",
    "files.progressAria": "Download progress for {name}",
    "files.backFolder": "Back",
    "files.backFolderAria": "Go back to parent folder",
    "status.summary": "Quick agent health summary",
    "status.connectionTitle": "Agent Status",
    "status.awaitingRead": "Waiting for status read.",
    "status.applicationTitle": "Application",
    "status.agentUpdateTitle": "Agent Update",
    "status.systemTitle": "System",
    "status.realtimeTitle": "Realtime and Integration",
    "status.localComputer": "Local computer",
    "status.transportState": "Transport",
    "status.disconnected": "Disconnected",
    "status.onlineSignal": "Online signal",
    "status.failedRead": "Failed to read status",
    "status.couldNotLoadAgentStatus": "Could not load agent status.",
    "status.nonCriticalDeferred": "Deferred",
    "status.nonCriticalDeferredUntil": "Traffic deferred until {until}",
    "status.nonCriticalNormal": "Normal",
    "status.nonCriticalReason": "Deferred reason",
    "status.checkingUpdate": "Checking for updates...",
    "status.notCheckedYet": "Never checked",
    "status.updatePendingReady": "Update {version} ready to install.",
    "status.updatePendingDeferred":
      "Update {version} ready — will install when the window is minimized/in tray.",
    "status.installingUpdate": "Starting update...",
    "status.updateDeferred": "Waiting for idle window",
    "status.updatePendingInstall": "Update pending installation",
    "status.updateDeferredDetail":
      "An update is ready but will only be installed when the agent window is minimized or in the tray (since {since}).",
    "store.searchPlaceholder": "Search app by name, id or publisher",
    "store.synced": "Store updated by sync{variant}",
    "store.newDataSync": "New store data received via sync",
    "store.noPackagesFound": "No packages found",
    "store.adjustSearchFilter": "Adjust the search filter.",
    "store.noDescription": "No description",
    "store.packageId": "ID: {id}",
    "store.catalogLoading": "Loading catalog...",
    "store.catalogRefreshing": "Refreshing catalog from server...",
    "store.checkingInstalled": "Checking installed apps...",
    "store.catalogLoaded": "Catalog loaded.",
    "store.appsAllowed": "Available apps: {count}",
    "store.catalogLoadFailure": "Failed to load allowed apps",
    "store.appMeta": "{publisher} | {version} | ID: {id}",
    "store.origin.winget": "Winget",
    "store.origin.chocolatey": "Chocolatey",
    "store.origin.custom": "Custom",
    "store.originTooltip.winget": "Source: Winget catalog (Microsoft)",
    "store.originTooltip.chocolatey": "Source: Chocolatey catalog",
    "store.originTooltip.custom": "Source: custom app (manually registered on the server)",
    "store.installedBadge": "Already installed",
    "store.installedBadgeTooltip": "The detection configured on the server found this app in this computer's inventory.",
    "store.installedAction": "Already installed",
    "store.installedActionTitle": "Already installed — no uninstall command available for this app.",
    "updates.unchecked": "Updates not checked",
    "updates.checking": "Checking pending updates...",
    "updates.clickCheckToList": 'Click "Check Updates" to list them.',
    "updates.availableCount": "{count} update(s) available",
    "updates.foundCount": "{count} update(s) found",
    "updates.nonePending": "No pending updates",
    "updates.checkError": "Failed to check updates",
    "updates.upgrade": "Upgrade",
    "updates.upgradingItem": "Upgrading {id}...",
    "updates.upgradeSuccess": "{id} upgraded successfully",
    "updates.upgradeError": "Failed to upgrade {id}: {error}",
    "updates.batchComplete": "Batch upgrade completed",
    "updates.upgradingSingle": "Upgrading {name}...",
    "updates.upgradingBatch": "Upgrading {current} of {total}: {name}",
    "updates.upgradingAction": "Upgrading...",
    "updates.queuedAction": "Waiting...",
    "updates.retry": "Try again",
    "updates.rowFailed": "Failed: {error}",
    "updates.runSuccessSummary": "Update complete: {succeeded} of {total} package(s).",
    "updates.runPartialSummary": "Update finished with failures: {succeeded} of {total} completed, {failed} failed.",
    "inventory.notLoaded": "Inventory not loaded",
    "inventory.collecting": "Collecting inventory data...",
    "inventory.initialLoadingText":
      "Fetching local cache and preparing data for display.",
    "inventory.hardware": "Hardware",
    "inventory.operatingSystem": "Operating System",
    "inventory.loggedUsers": "Logged Users",
    "inventory.volumes": "Volumes (logical_drives)",
    "inventory.networkInterfaces": "Network Interfaces",
    "inventory.printers": "Printers",
    "inventory.memoryModules": "Memory (Modules)",
    "inventory.monitors": "Monitors",
    "inventory.gpu": "GPU",
    "inventory.battery": "Battery",
    "inventory.bitlocker": "BitLocker",
    "inventory.cpuInfo": "CPU Info",
    "inventory.startupItems": "Startup Items",
    "inventory.refreshStartupItems": "Refresh startup items",
    "inventory.searchStartupPlaceholder":
      "Search startup item by name, path, user or source",
    "inventory.autoexec": "Autoexec",
    "inventory.installedSoftware": "Installed Software",
    "inventory.refreshSoftware": "Refresh software",
    "inventory.searchSoftwarePlaceholder":
      "Search software by name, version, publisher, source or date",
    "inventory.networkConnections": "Network Connections",
    "inventory.listeningPorts": "Listening Ports",
    "inventory.openConnections": "Open Connections",
    "inventory.refreshConnections": "Refresh ports and connections",
    "inventory.refreshListeningPorts": "Refresh listening ports",
    "inventory.searchConnectionsPlaceholder":
      "Search by process, port, address...",
    "inventory.noneSoftwareFound": "No software found.",
    "inventory.noneStartupFound": "No startup item found.",
    "inventory.noneListeningPortFound": "No port found.",
    "inventory.noneOpenConnectionFound": "No connection found.",
    "inventory.visibleTotal": "Visible total: {visible}",
    "inventory.visibleInventoryTotal":
      "Visible total: {visible} | Inventory total: {total}",
    "inventory.collectingNow": "Collecting inventory...",
    "inventory.collectedAt": "Collected at {date}",
    "inventory.updated": "Inventory updated.",
    "inventory.collectFailed": "Failed to collect inventory",
    "inventory.initialCollectFailed":
      "Failed to collect the initial data. Click Collect Inventory to try again.",
    "inventory.exportPdfRunningFeedback": "Exporting inventory to PDF...",
    "inventory.exportPdfRunningStatus": "PDF export in progress...",
    "inventory.exportNoFile": "No file returned from the server",
    "inventory.exportNoPath": "Failed: no path returned",
    "inventory.exportPdfSuccessFeedback": "PDF exported: {path}",
    "inventory.exportPdfSuccessStatus": "PDF created successfully at: {path}",
    "inventory.exportPdfError": "Failed to export PDF: {error}",
    "inventory.osqueryInstalled": "osquery: installed ({path})",
    "inventory.osqueryNotDetected":
      "osquery: not detected (package: {packageId})",
    "inventory.osqueryCheckError": "osquery: error while checking ({error})",
    "inventory.installingOsquery": "Installing osquery via winget...",
    "inventory.osqueryInstalledFeedback": "osquery installation completed.",
    "support.title": "Support",
    "support.subtitle": "Tickets linked to this agent",
    "support.myTickets": "My Tickets",
    "support.noTickets": "No tickets.",
    "support.closeTicketTitle": "Close Ticket",
    "support.noRating": "No rating",
    "support.finalStateOptional": "Final state (optional)",
    "support.closeWithDefaultState": "Close with default state",
    "support.customFinalStateGuidPlaceholder": "GUID of custom final state",
    "support.closingCommentOptional": "Closing comment (optional)",
    "support.describeAppliedSolution": "Describe the applied solution...",
    "support.comments": "Comments",
    "support.writeCommentPlaceholder": "Write a comment...",
    "support.openTicketTitle": "Open Ticket",
    "support.ticketTitle": "Title *",
    "support.problemSummary": "Problem summary",
    "support.select": "Select...",
    "support.templateNone": "No template",
    "support.templateSelectDepartment": "Select the department first",
    "support.ticketFields": "Ticket data",
    "support.ticketAnswers": "Template answers",
    "support.templateLabel": "Template: {name}",
    "support.formatLike": "{label}: enter a value like {example}",
    "support.formatMismatch": "{label} does not match the required format.",
    "support.minValueHint": "{label}: minimum value is {min}",
    "support.maxValueHint": "{label}: maximum value is {max}",
    "support.templateQuestions": "Template questions",
    "support.templateFields": "Department fields",
    "support.yes": "Yes",
    "support.no": "No",
    "support.fieldRequired": "Fill in the required fields: {fields}",
    "support.departmentFormLoading": "Please wait: still loading the department fields...",
    "support.selectOneOrMore": "Select one or more options",
    "support.currentValue": "(current value)",
    "support.commaSeparatedValues": "Separate values with commas",
    "support.category.hardware": "Hardware",
    "support.category.software": "Software",
    "support.category.network": "Network",
    "support.category.access": "Access / Permissions",
    "support.category.email": "Email",
    "support.category.printer": "Printer",
    "support.category.vpn": "VPN",
    "support.category.other": "Other",
    "support.priority.low": "Low",
    "support.priority.medium": "Medium",
    "support.priority.high": "High",
    "support.priority.critical": "Critical",
    "support.descriptionRequired": "Description *",
    "support.describeProblemDetails": "Describe the problem in detail...",
    "support.fillTitleDescription": "Fill in title and description",
    "support.selectDepartment": "Select the department responsible for the ticket",
    "support.sending": "Sending...",
    "support.submittingTicket": "Submitting ticket...",
    "support.ticketCreatedSuccess": "Ticket created successfully!",
    "support.ticketCreateError": "Failed to create ticket: {error}",
    "support.ticketListLoadError": "Failed to load tickets: {error}",
    "support.staleCache": "No connection to the server — read-only mode. Showing cached tickets, which may be outdated.",
    "support.serverOffline": "No communication with the server — read-only mode. Creating tickets and posting comments is unavailable.",
    "support.commentOfflineHint": "No communication with the server — comments cannot be sent right now.",
    "cache.updatedAt": "Cached {time}.",
    "support.ticketLoadError": "Failed to open ticket: {error}",
    "support.enterComment": "Enter a comment",
    "support.commentSent": "Comment sent",
    "support.attachFile": "Attach",
    "support.attachFileHint": "Attach a file (or paste a screenshot with Ctrl+V)",
    "support.attachScreenshot": "Screenshot",
    "support.attachScreenshotHint": "Screenshot (crop, arrows and annotations)",
    "support.attachHint": "Attach files or paste a screenshot (Ctrl+V)",
    "support.removeAttachment": "Remove attachment",
    "support.attachmentSending": "sending",
    "support.viewImage": "View image",
    "support.attachmentSent": "Attachment sent: {name}",
    "support.attachmentError": "Attachment {name} failed: {error}",
    "support.attachmentReadError": "Could not read file {name}",
    "support.attachmentUploading": "Wait for the attachments to finish uploading",
    "support.attachmentScreenshotUnavailable": "Screenshot capture is unavailable in this build",
    "support.attachmentScreenshotWrongTarget": "The screenshot arrived after you switched ticket/screen and was discarded so it would not be attached to the wrong place. Capture again.",
    "support.attachmentNoTicket": "Open a ticket before attaching files",
    "support.attachmentsSent": "Attachments sent: {count}",
    "support.commentAttachmentTooLarge": "{name} ({size}) exceeds the comment attachment limit ({limit}). Send it from the ticket attachments panel.",
    "support.commentAttachmentTypeBlocked": "Type not allowed in the conversation: {name}. Use the ticket attachments panel for other formats.",
    "support.commentAttachmentUseRepository": "Large files belong to the ticket repository (attachments panel).",
    "support.newTicketAttachmentTypeBlocked": "Attachment not sent: type {type} is not allowed ({name}). Adjust the file or attach it after the ticket is created.",
    "support.newTicketAttachmentTooLarge": "Attachment not sent: {name} ({size}) exceeds the ticket limit of {limit}. Attach a smaller version.",
    "support.newTicketAttachmentSettingsUnavailable": "Could not load the ticket attachment limits; the server will validate the upload.",
    "support.commentAttachmentNoId": "Comment created, but the files could not be attached.",
    "support.commentDeleted": "deleted",
    "support.ticketAttachments": "Ticket attachments",
    "support.attachmentsEmpty": "No attachments on this ticket.",
    "support.attachmentsOriginRepository": "Ticket repository",
    "support.attachmentsOriginComment": "Conversation",
    "support.saveAttachment": "Save",
    "support.saveAs": "Save as...",
    "support.saveAsDialogTitle": "Save attachment",
    "support.attachmentSaved": "File saved to {path}",
    "support.commentSendError": "Failed to send comment: {error}",
    "support.commentsOffline": "No connection to the server — comments are unavailable right now.",
    "support.invalidRating": "Invalid rating. Provide a value from 0 to 5.",
    "support.closing": "Closing...",
    "support.ticketClosedSuccess": "Ticket closed successfully",
    "support.ticketCloseError": "Failed to close ticket: {error}",
    "support.agentLabel": "Agent: {name}",
    "support.serverNotConfigured":
      "Server not configured. Configure it in Debug.",
    "support.noTicketsPrompt":
      'No tickets at the moment. Click "+ New Ticket" to open one.',
    "support.defaultOpenStatus": "Open",
    "support.untitledTicket": "(Untitled)",
    "support.openedAtShort": "Opened {date}",
    "support.updatedAt": "Updated {date}",
    "support.closedAt": "Closed {date}",
    "support.ticketOpenedAt": "Opened at: {date}",
    "support.ratingDisplay": "Rating: {rating}",
    "support.ratedAt": "Rated at: {date}",
    "support.ratedBy": "Rated by: {name}",
    "support.loadingComments": "Loading comments...",
    "support.noComments": "No comments.",
    "support.commentLoadError": "Failed to load comments: {error}",
    "support.user": "User",
    "support.you": "You",
    "support.supportTeam": "Support",
    "support.internal": "Internal",
    "support.closedStatus": "Closed",
    "support.closedTitle": "Ticket closed",
    "support.closedNotice": "Closed on {date}. To comment, reopen the ticket.",
    "support.closedNoticeNoDate": "This ticket is closed. To comment, reopen the ticket.",
    "support.reopenTicket": "Reopen ticket",
    "support.reopenConfirm": "Reopen this ticket? The previous rating will be discarded.",
    "support.reopening": "Reopening...",
    "support.reopenSuccess": "Ticket reopened",
    "support.reopenError": "Failed to reopen ticket: {error}",
    "support.commentsBlocked": "Ticket closed: reopen it to comment.",
    "support.rateTitle": "Rate the support",
    "support.rateHint": "Your rating helps us improve support.",
    "support.ratingGiven": "Support rating",
    "support.ratingFeedbackPlaceholder": "Leave a comment (optional)",
    "support.submitRating": "Submit rating",
    "support.ratingSending": "Submitting rating...",
    "support.ratingSuccess": "Rating submitted. Thank you!",
    "support.ratingError": "Failed to submit rating: {error}",
    "support.selectRating": "Select a rating from 1 to 5",
    "support.searchPlaceholder": "Search by title, category or #ID",
    "support.toggleFilters": "Show/hide filters",
    "support.filterStatus": "Filter by situation/status",
    "support.filterPriority": "Filter by priority",
    "support.filterDefault": "Open and awaiting rating",
    "support.filterAwaiting": "Awaiting rating",
    "support.filterOpenOnly": "Open only",
    "support.filterClosedOnly": "Closed",
    "support.filterAll": "All",
    "support.filterAllPriorities": "All priorities",
    "support.clearFilters": "Clear filters",
    "support.resultsCount": "{count} ticket(s)",
    "support.noTicketsFiltered": "No tickets match the filters.",
    "support.awaitingRatingBadge": "Awaiting rating",
    "knowledge.title": "Knowledge Base",
    "knowledge.subtitle": "PC maintenance and troubleshooting articles",
    "knowledge.refresh": "Refresh knowledge base",
    "knowledge.searchPlaceholder": "Search by title, category, tag or content",
    "knowledge.loadingArticles": "Loading articles...",
    "knowledge.article": "Article",
    "knowledge.noArticlesFound": "No articles found.",
    "knowledge.loadError": "Failed to load knowledge base.",
    "knowledge.retry": "Retry",
    "knowledge.staleCache": "No connection to the server — showing cached knowledge base (it may be outdated).",
    "knowledge.pagesTitle": "Article pages",
    "knowledge.imageZoom": "Zoom image",
    "knowledge.imageZoomHint": "Click to zoom in · mouse wheel = zoom · drag or arrow keys = pan · Esc or double click = close",
    "knowledge.imageClose": "Close",
    "knowledge.imageUnavailable": "Image unavailable right now.",
    "automation.title": "Automation",
    "automation.subtitle": "Local policy sync and tasks applied to the agent",
    "automation.includeScriptContent": "Include script content in manual sync",
    "automation.notes": "Notes",
    "automation.noSyncYet": "No sync executed yet.",
    "automation.localExecution": "Local Execution",
    "automation.pendingCallbacks": "{count} pending callbacks",
    "automation.ackResultMessage":
      "ACK and RESULT are sent immediately when possible and enter a persistent queue when the backend is unavailable.",
    "automation.resolvedTasks": "Resolved Tasks",
    "automation.zeroTasks": "{count} tasks",
    "automation.noPolicyLoaded": "No policy loaded.",
    "automation.recentExecutions": "Recent Executions",
    "automation.zeroExecutions": "{count} executions",
    "automation.noExecutions": "No executions recorded.",
    "automation.awaitingConfig": "Waiting for configuration",
    "automation.synchronized": "Synchronized",
    "automation.noCommunication": "No communication",
    "automation.noChanges": "No changes",
    "automation.newOrLocalPolicy": "New or local policy",
    "automation.connection": "Connection",
    "automation.tasks": "Tasks",
    "automation.pendingCallbacksLabel": "Pending callbacks",
    "automation.upToDate": "UpToDate",
    "automation.lastSync": "Last sync",
    "automation.lastAttempt": "Last attempt",
    "automation.localCache": "Local cache",
    "automation.generatedAt": "Policy generated at {date}",
    "automation.manualSyncWithScript":
      "Manual sync with script content enabled",
    "automation.lastErrorLine": "Last error: {error}",
    "automation.noAlerts": "No alerts at the moment.",
    "automation.noneResolvedTasks": "No tasks resolved for the agent.",
    "automation.action": "Action",
    "automation.scope": "Scope",
    "automation.notifyPrompt": "Notifies user (Prompt)",
    "automation.notifyPromptNoDefer": "Notifies user (Prompt, no defer)",
    "automation.notifyPromptTimeout": "{base} · {seconds}s",
    "automation.notifyToastBefore": "Agent toast before execution",
    "automation.notifyToastAfter": "Agent toast after completion",
    "automation.notifyNativeToastBefore": "Native toast before execution",
    "automation.notifyNativeToastAfter": "Native toast after completion",
    "automation.updatedAt": "Updated at",
    "automation.untitledTask": "Untitled task",
    "automation.viewLogs": "View logs",
    "automation.hideLogs": "Hide logs",
    "automation.pendingCallbackChip": "Pending callback",
    "automation.executionTitle": "Execution",
    "automation.summary": "Summary",
    "automation.errorLabel": "Error",
    "automation.start": "Start",
    "automation.end": "End",
    "automation.inProgress": "In progress",
    "automation.duration": "Duration",
    "automation.loadingState": "Loading automation state...",
    "automation.waitingServerConfig":
      "Automation is waiting for server/token configuration.",
    "automation.lastErrorState": "Automation has a last recorded error.",
    "automation.policyLoadedSuccess": "Policy loaded successfully.",
    "automation.policyLoadedLocal":
      "Local policy loaded with no current backend communication.",
    "automation.loadFailed": "Failed to load automation: {error}",
    "automation.syncingPolicy": "Syncing policy...",
    "automation.syncWarning": "Policy synced with warning.",
    "automation.syncSuccess": "Policy synced successfully.",
    "automation.syncFailed": "Policy sync failed: {error}",
    "debug.subtitle": "Debug - remote server connection settings",
    "debug.agentStatusTitle": "Agent Status",
    "debug.hardwareIdentityTitle": "Hardware Identity",
    "debug.connectionSettings": "Connection Settings",
    "debug.apiServer": "API Server (HTTP/HTTPS)",
    "debug.authToken": "Authentication Token (API)",
    "debug.natsServer": "NATS Server (Commands)",
    "debug.agentId": "Agent ID (NATS)",
    "debug.sensorsTitle": "Sensors (monitoring)",
    "debug.sensorsSubtitle": "Sensor engine state, next collection and the latest results collected on this agent.",
    "debug.sensorsRefresh": "Refresh",
    "debug.sensorsRunAll": "Collect all now",
    "debug.sensorsResync": "Resync policy",
    "debug.sensorsAuto": "Refresh every 5 s",
    "debug.sensorsEngineTitle": "Sensor engine",
    "debug.sensorsEmpty": "No sensors configured for this agent.",
    "debug.sensorsNoMeasure": "no measurements recorded",
    "debug.sensorsHistoryTitle": "Latest collections",
    "debug.sensorsColName": "Name",
    "debug.sensorsColKey": "Key",
    "debug.sensorsColType": "Type",
    "debug.sensorsColTarget": "Target",
    "debug.sensorsColInterval": "Interval",
    "debug.sensorsColNext": "Next",
    "debug.sensorsColLast": "Last",
    "debug.sensorsColScript": "Script",
    "debug.sensorsColChannels": "Channels",
    "debug.sensorsColActions": "Actions",
    "debug.sensorsRunNow": "Collect now",
    "debug.sensorsDetails": "Details",
    "debug.sensorsDetailsHide": "Hide",
    "debug.sensorsScriptNotCached": "script not cached",
    "debug.sensorsResyncHint": "use \"Resync policy\"",
    "debug.sensorsOverdue": "overdue",
    "debug.sensorsChannelPrimary": "primary",
    "debug.sensorsDetailChannels": "Declared channels",
    "debug.sensorsDetailLastResults": "Latest results",
    "debug.sensorsDetailDeclared": "Declared",
    "debug.sensorsNoResults": "No collection recorded in the current window.",
    "debug.sensorsHistoryChannels": "channels",
    "debug.sensorsEngineFingerprint": "Policy fingerprint",
    "debug.sensorsEngineLastSync": "Last sync",
    "debug.sensorsEngineBackoff": "Backoff",
    "debug.sensorsEngineBackoffOn": "active until",
    "debug.sensorsEngineBackoffOff": "inactive",
    "debug.sensorsEngineDisabled": "Engine disabled",
    "debug.sensorsEnginePolicyLoaded": "Policy loaded",
    "debug.sensorsEngineInFlight": "Collection in flight",
    "debug.sensorsEngineConcurrency": "Concurrency",
    "debug.sensorsEngineTick": "Cadence",
    "debug.sensorsEngineLastError": "Last engine error",
    "debug.sensorsEnginePending": "Pending samples",
    "debug.sensorsEngineOldestPending": "Oldest pending",
    "debug.sensorsEngineLastFlush": "Last flush",
    "debug.sensorsEngineFlushBackoff": "Flush backoff",
    "debug.sensorsEnginePruned": "Pruned (retention)",
    "debug.sensorsEngineFlush": "Flush",
    "debug.sensorsEngineDefault": "Default interval",
    "debug.sensorsCountLabel": "{count} sensor(s) loaded",
    "debug.sensorsEmptyTitle": "No sensors to display",
    "debug.sensorsEmptyHintLoaded": "The server declared no sensors for this agent. Use {action} to force a collection.",
    "debug.sensorsEmptyHintUnloaded": "The engine has not loaded the policy yet. Use {action} to fetch the list from the server.",
    "debug.sensorsRunNowHint": "Schedule an immediate collection for this sensor",
    "debug.sensorsDetailsHint": "Show or hide this sensor's details",
    "debug.sensorsHistoryWhen": "When",
    "debug.sensorsHistoryDuration": "Duration",
    "debug.sensorsColError": "Error",
    "debug.sensorsHistoryTotal": "{count} collection(s) in the current window",
    "debug.sensorsApiUnavailable": "Agent API unavailable for sensors.",
    "debug.sensorsStatusLoaded": "Sensors loaded: {count}.",
    "debug.sensorsStatusFlushBackoff": "Offline flush in backoff; samples retained locally.",
    "debug.sensorsStatusEmpty": "No sensors configured.",
    "debug.sensorsStatusError": "Failed to load sensors: {error}",
    "debug.sensorsStatusEngineError": "Sensor engine error: {error}",
    "debug.sensorsStatusDisabled": "Sensor engine disabled — no collection will be scheduled.",
    "debug.sensorsStatusBackoff": "Engine in backoff — collections temporarily suspended.",
    "debug.sensorsRunning": "Scheduling collection...",
    "debug.sensorsRunScheduled": "Collection scheduled: {message}",
    "debug.sensorsRunError": "Failed to schedule collection: {error}",
    "debug.sensorsResyncing": "Resyncing policy...",
    "debug.sensorsResyncScheduled": "Resync scheduled: {message}",
    "debug.sensorsResyncError": "Failed to resync policy: {error}",
    "debug.p2pFirstInstall": "Automation: install via P2P-first (test)",
    "debug.p2pFalseOption": "false (use Winget CLI)",
    "debug.p2pTrueOption": "true (try P2P and fallback to Winget)",
    "debug.testResponse": "Connection test response",
    "debug.offlineDisconnected": "Offline / Disconnected",
    "debug.serverLabel": "server: {server}",
    "debug.statusLoadError": "Failed to load status: {error}",
    "debug.saving": "Saving...",
    "debug.savedSuccess": "Configuration saved successfully.",
    "debug.saveError": "Failed to save: {error}",
    "debug.testingConnection": "Testing connection...",
    "debug.connectedSuccess": "Connected successfully.",
    "debug.connectionFailure": "Connection failed: {error}",
    "debug.networkToggle": "Available on network",
    "debug.networkToggleHint": "Allows other machines on the network to access this interface",
    "chat.subtitle": "AI Chat - talk to the AI to manage your computer",
    "chat.offlineBanner":
      "No communication with the server — the chat is unavailable until the connection returns.",
    "chat.offlineBannerApi":
      "Management server unreachable (API is down) — the chat returns as soon as communication is restored.",
    "chat.offlineBannerTransport":
      "No connection to the server (transport) — the chat returns as soon as the connection is restored.",
    "chat.sendOfflineHint": "No communication with the server — the message may not get a reply.",
    "chat.memories": "Memories",
    "chat.apiServerOptional": "API Server (optional)",
    "chat.agentTokenOptional": "Agent Token (optional)",
    "chat.modelCompatibility": "Model (compatibility)",
    "chat.maxTokensOptional": "Max Tokens (optional)",
    "chat.assistantInstructionsOptional": "Assistant Instructions (Optional)",
    "chat.systemPromptPlaceholder":
      "Example: Answer with a focus on corporate inventory and always cite risks before executing actions.",
    "chat.configUsesDebugFallback":
      "If endpoint/token are empty, chat automatically uses apiScheme/apiServer/authToken from the Debug tab.",
    "chat.notifyPreview": "Show content preview in notifications",
    "chat.notifyPreviewHint":
      "When off, the notification only says there is something new in the chat (reply or question); content is not shown on the lock screen.",
    "chat.inputPlaceholder":
      "Type your message... (Enter to send, Shift+Enter for a new line)",
    "chat.screenshot": "Capture screen",
    "chat.screenshotHint": "Take a screenshot of the screen, an area or a window",
    "chat.screenshotAttached": "Screenshot attached — it will be sent with the next message",
    "chat.screenshotRemove": "Remove attachment",
    "chat.screenshotLimit": "No screenshot limit per message — all are sent",
    "chat.onlyImages": "Only images can be pasted into the chat (other file types are not accepted yet)",
    "chat.pasteImageFailed": "Could not read the pasted image",
    "chat.screenshotAttachmentTypeBlocked":
      "This image type is not allowed by the server attachment settings",
    "chat.screenshotAttachmentTooLarge":
      "Image exceeds the chat attachment limit ({limit}) — size: {size}",
    "chat.screenshotAttachmentsDisabled":
      "Image attachments are disabled by the server attachment settings",
    "chat.a2uiJsonToggle": "Interface JSON (click to show)",
    "chat.a2uiUnsupported": "⚠ Component not supported by this app version: {components}",
    "chat.a2uiIncomplete":
      "The interactive interface was not completed — the response was interrupted before the components were sent. Ask the AI to generate it again.",
    "chat.a2uiRenderFailed": "The generated interactive interface could not be displayed.",
    "chat.a2uiIncompleteDetail":
      "The interactive interface was not completed (surface: {surfaces}) — the response came without the components. Ask the AI to generate it again.",
    "screenshot.overlayHint": "Drag to select an area or click a window; the wheel zooms and the middle button pans the print",
    "screenshot.overlayWindowsHint": "W lists the open windows",
    "screenshot.annotRect": "Rectangle",
    "screenshot.annotCircle": "Circle/ellipse",
    "screenshot.annotMagnify": "Magnifier (drag over a small area to enlarge it)",
    "screenshot.annotArrow": "Arrow",
    "screenshot.annotPen": "Pen",
    "screenshot.annotMarker": "Highlighter",
    "screenshot.annotText": "Text",
    "screenshot.annotUndo": "Undo (Ctrl+Z)",
    "screenshot.annotRedo": "Redo (Ctrl+Y)",
    "screenshot.annotClear": "Clear annotations",
    "screenshot.annotReselect": "Select again",
    "screenshot.annotConfirm": "Confirm capture",
    "screenshot.annotCancel": "Cancel capture",
    "screenshot.zoomIn": "Zoom in (wheel or +)",
    "screenshot.zoomOut": "Zoom out (wheel or -)",
    "screenshot.zoomFit": "Fit to screen (0)",
    "screenshot.zoomArea": "Fit the selected area to the screen",
    "screenshot.zoomHint": "Zoom: wheel or + / - · pan: middle button, Shift+wheel or arrow keys",
    "screenshot.annotDrag": "Drag to move the toolbar",
    "screenshot.widthThin": "Thin stroke",
    "screenshot.widthMedium": "Medium stroke",
    "screenshot.widthThick": "Thick stroke",
    "screenshot.hideAgentWindow": "Hide the agent window while capturing (it will not appear in the shot)",
    "screenshot.imageFormat": "Image format",
    "screenshot.imageFormatAuto": "Automatic — PNG lossless (compatible)",
    "screenshot.imageFormatWebp": "WebP lossless (smaller file; confirm your vision provider accepts it)",
    "screenshot.imageFormatPng": "PNG (maximum compatibility)",
    "screenshot.annotLine": "Straight line",
    "screenshot.annotBlur": "Blur (drag over the area)",
    "screenshot.annotColorCustom": "Custom color (opens the palette)",
    "screenshot.annotStep": "Step numbering (click to number)",
    "screenshot.annotEraser": "Eraser (click a mark)",
    "screenshot.copy": "Copy image",
    "screenshot.copied": "Image copied to the clipboard",
    "screenshot.copyFailed": "Failed to copy the image",
    "screenshot.imageExpired": "The full image is no longer in memory; capture again to view it larger.",
    "screenshot.fullBlocked": "Whole-screen capture is disabled by the privacy policy — select a window instead.",
    "screenshot.windowRequired": "The policy requires capturing a specific window — click the desired window.",
    "screenshot.llmHint": "The AI requested this capture ({reason}) — select the area or window",
    "screenshot.full": "Whole screen",
    "screenshot.window": "Focused window",
    "screenshot.cancel": "Cancel",
    "screenshot.capturing": "Capturing the screen...",
    "screenshot.failed": "Screen capture failed",
    "screenshot.unavailable": "Screen capture is unavailable in this build",
    "screenshot.overlayImageFailed": "Could not display the captured screen. Try again.",
    "screenshot.annotComposeFailed": "Failed to compose the annotations: {error}",
    "screenshot.prepareTimeout": "The screenshot capture did not respond. Try again.",
    "screenshot.noWindow": "No eligible window to capture",
    "screenshot.llmCaptured": "Screenshot captured at the AI request",
    "screenshot.capturedNow": "Screenshot captured",
    "screenshot.privacyButton": "Privacy",
    "screenshot.privacyTitle": "Screen capture privacy",
    "screenshot.consentLabel": "AI authorization",
    "screenshot.consentPerCapture": "The AI asks for your authorization on every capture",
    "screenshot.consentDisabled": "AI capture requests are disabled",
    "screenshot.allowAiCapture": "Allow the AI to request screen captures",
    "screenshot.perCaptureHint": "Authorization is requested individually on each capture — there is no permanent permission.",
    "screenshot.allowSessionCapture": "Always allow (the AI stops asking for authorization)",
    "screenshot.sessionHint": "Stays in effect until you uncheck it (or click \"Reset to defaults\") and survives agent restarts/updates. Blocklist, quota and audit still apply.",
    "screenshot.consentSession": "The AI is authorized to capture without asking (permanent permission)",
    "screenshot.viewLarger": "Click to view larger",
    "screenshot.usage": "Captures used: {used} of {max} per {minutes} min",
    "screenshot.blockedLabel": "Blocked processes (one per line, partial name allowed)",
    "screenshot.blockedPlaceholder": "e.g. keepass | bitwarden | 1password",
    "screenshot.allowFullScreen": "Allow the AI to capture the whole screen",
    "screenshot.requireWindow": "Require the AI to capture a specific window",
    "screenshot.maxCaptures": "Max captures",
    "screenshot.windowMinutes": "Window (min)",
    "screenshot.savePolicy": "Save policy",
    "screenshot.policySaved": "Capture policy saved",
    "screenshot.resetPolicy": "Reset to defaults",
    "screenshot.resetPolicyConfirm": "Reset the capture policy to defaults? The permanent capture permission is revoked and AI capture requests are ENABLED again.",
    "screenshot.policyReset": "Capture policy restored to defaults",
    "screenshot.loadFailed": "Failed to load privacy settings: {error}",
    "screenshot.saveFailed": "Failed to save policy: {error}",
    "screenshot.resetFailed": "Failed to reset to defaults: {error}",
    "screenshot.auditTitle": "Recent captures (audit)",
    "screenshot.auditEmpty": "No capture recorded yet.",
    "screenshot.auditByLlm": "AI",
    "screenshot.auditGranted": "authorized",
    "screenshot.auditGrantedSession": "authorized (always allow)",
    "screenshot.auditDenied": "denied",
    "screenshot.auditCancelled": "cancelled",
    "screenshot.auditManual": "user",
    "screenshot.annotSpotlight": "Spotlight (dims everything around the dragged area)",
    "screenshot.saveFile": "Save screenshot to file (Ctrl+S)",
    "screenshot.copyPath": "Copy the saved file path",
    "screenshot.copyPathEmpty": "Save the screenshot to a file before copying its path",
    "screenshot.pathCopied": "Path copied: {path}",
    "screenshot.copyPathFailed": "Could not copy the file path",
    "screenshot.saveUnavailable": "Saving screenshots is unavailable in this build",
    "screenshot.saveFileFailed": "Failed to save the screenshot: {error}",
    "screenshot.savedTo": "Screenshot saved to {path}",
    "screenshot.evidenceMode": "Evidence mode (watermark with date/time, host and SHA-256)",
    "screenshot.evidencePreparing": "Building the evidence block...",
    "screenshot.evidenceOff": "Evidence mode disabled",
    "screenshot.evidenceOn": "Evidence mode enabled (SHA-256 {sha}…)",
    "screenshot.evidenceNoHash": "The SHA-256 hash could not be obtained in this build; the shot keeps date/time and host",
    "screenshot.evidenceCaptured": "Screenshot in evidence mode",
    "screenshot.evidenceWhen": "Date/time (UTC)",
    "screenshot.evidenceHost": "Host",
    "screenshot.evidenceSha": "SHA-256",
    "screenshot.evidenceShaUnavailable": "unavailable",
    "screenshot.evidenceSize": "Dimensions",
    "screenshot.evidenceBadge": "EVIDENCE",
    "screenshot.shortcuts": "R rectangle · C circle · S spotlight · A arrow · L line · P pen · M highlighter · B blur · Z magnifier · N step · T text · E eraser · Shift shape/angle · 1–4 colors · W windows · Ctrl+C copy · Ctrl+S save · Ctrl+Z/Y undo/redo · Esc cancel",
    "screenshot.windowPickerTitle": "Choose a window to capture",
    "screenshot.windowSearch": "Search window...",
    "screenshot.windowSearchEmpty": "No window found",
    "screenshot.windowUntitled": "(untitled)",
    "screenshot.menuLabel": "More capture options (delay, scrolling and gallery)",
    "screenshot.menuCaptureNow": "Capture now",
    "screenshot.delay3": "Capture in 3 seconds",
    "screenshot.delay5": "Capture in 5 seconds",
    "screenshot.delay10": "Capture in 10 seconds",
    "screenshot.delayHint": "Capturing in {seconds}s — Esc cancels",
    "screenshot.delayCancel": "Cancel",
    "screenshot.scrollingCapture": "Scrolling capture",
    "screenshot.scrollingPreparing": "Capturing the window scroll...",
    "screenshot.scrollingUnavailable": "Scrolling capture is unavailable in this build",
    "screenshot.scrollingFailed": "Scrolling capture failed",
    "screenshot.scrollingTruncated": "The scrolling capture hit the scroll limit and may be incomplete",
    "screenshot.scrollingLabel": "scrolling capture ({scrolls} scrolls)",
    "screenshot.ocrAction": "Extract text (OCR)",
    "screenshot.ocrRunning": "Extracting text from the screenshot...",
    "screenshot.ocrUnavailable": "OCR is unavailable in this build",
    "screenshot.ocrEngineUnavailable": "The Windows OCR engine is not available (install the OCR language pack)",
    "screenshot.ocrEmpty": "No text recognized in this screenshot",
    "screenshot.ocrFailed": "Failed to extract text: {error}",
    "screenshot.ocrCopy": "Copy text",
    "screenshot.ocrCopied": "Text copied",
    "screenshot.ocrCopyFailed": "Could not copy the text",
    "screenshot.galleryButton": "Recent captures",
    "screenshot.galleryTitle": "Recent captures",
    "screenshot.galleryEmpty": "No capture saved in the gallery yet.",
    "screenshot.galleryLimit": "The gallery keeps at most {max} captures.",
    "screenshot.galleryShowing": "Showing {shown} of {total} captures (the rest are still kept).",
    "screenshot.galleryFolder": "Copy gallery folder",
    "screenshot.galleryDisabled": "The capture gallery is disabled by policy",
    "screenshot.galleryReattach": "Reattach",
    "screenshot.gallerySaveAs": "Save as",
    "screenshot.galleryDelete": "Delete",
    "screenshot.galleryDeleteConfirm": "Delete this capture from disk and from the gallery?",
    "screenshot.galleryDeleted": "Capture deleted",
    "screenshot.galleryDeleteFailed": "Failed to delete the capture: {error}",
    "screenshot.galleryReadFailed": "Could not read the capture file",
    "screenshot.galleryStorageFull": "Could not save the gallery: local storage is full",
    "screenshot.galleryTrimmed": "Local storage is full: the gallery kept only the {count} most recent captures",
    "chat.queuedTag": "queued",
    "chat.queueFull": "Queue is full (max. {max}). Wait for the current response.",
    "chat.questionCancelled": "Question cancelled — chat processing was interrupted.",
    "chat.answerTag": "your answer",
    "chat.waitingAnswer": "Waiting for your answer...",
    "chat.questionDockBadge": "Waiting for your answer",
    "chat.questionDockHint":
      "Answer in the panel below — pick an option or type freely.",
    "chat.questionDockPlaceholder": "Or type your own answer...",
    "chat.logsTitle": "AI Chat Logs",
    "chat.localMemories": "Local Memories",
    "chat.noMemoryFound": "No memory found.",
    "chat.stopping": "Stopping...",
    "chat.thinking": "Thinking...",
    "chat.responseInterrupted": "_Response interrupted by the user._",
    "chat.a2uiInterrupted":
      "_The interactive interface is incomplete (the response was interrupted)._",
    "chat.a2uiNotShown":
      "_The interactive interface for this response could not be displayed._",
    "chat.timeout": "_Response timed out. Please try again._",
    "chat.streamSlow": "_The response is taking longer than expected. You can wait or click Stop._",
    "chat.activity.connecting": "One moment…",
    "chat.activity.model": "Analyzing your request…",
    "chat.activity.planning": "Planning the action…",
    "chat.activity.executingOne": "Running: {tool}…",
    "chat.activity.executingMany": "Running {count} tools…",
    "chat.activity.composing": "Completing the requested action…",
    "chat.activity.composingStep": "Composing the answer…",
    "chat.activity.rescue": "Reconnecting — resending tool results…",
    "chat.activity.fallback": "Switching to standard response…",
    "chat.activity.round": "Step {round} of {max}",
    "chat.activity.roundOnly": "Step {round}",
    "chat.activity.executingStep": "{tool} ({done} of {total})…",
    "chat.errorUnknown": "Error: {error}",
    "chat.maxTokensValidation": "Max Tokens must be 0 or greater",
    "chat.configSavedSuccess": "AI configuration saved successfully",
    "chat.configSaveError": "Failed to save configuration: {error}",
    "chat.configTesting": "Testing AI configuration...",
    "chat.configTestSuccess": "Test completed successfully{suffix}",
    "chat.configTestFailure": "Configuration test failed: {error}",
    "chat.toolsLoadError": "Failed to load tools",
    "chat.noLogsYet": "(no chat logs yet)",
    "chat.logsLoadError": "Failed to load logs: {error}",
    "chat.updatedAt": "(updated: {date})",
    "chat.memoriesLoadError": "Failed to load memories: {error}",
    "chat.memoryDeleteError": "Failed to delete memories: {error}",
    "chat.cleared": "Chat cleared",
    "chat.clearError": "Error: {error}",
    "chat.invalidInternalLink": "Invalid internal link: {url}",
    "chat.openTicketError": "Could not open the ticket: {error}",
    "chat.openKnowledgeArticleError": "Could not open the knowledge base article.",
    "action.delete": "Delete",
    "action.cancel": "Cancel",
    "p2p.nativeSubtitle":
      "Native P2P: discovery, hybrid distribution and temporary cache",
    "p2p.status": "Status",
    "p2p.transfers": "Transfers in Progress",
    "p2p.openFolder": "Open P2P downloads folder",
    "p2p.artifactsLocal": "Local Artifacts",
    "p2p.peersDiscovered": "Discovered Peers",
    "p2p.configuration": "P2P Configuration",
    "p2p.audit": "Audit",
    "p2p.selectFileToPublish": "Select File to Publish",
    "p2p.deleteAll": "Delete All",
    "p2p.artifact": "Artifact",
    "p2p.size": "Size",
    "p2p.checksum": "Checksum",
    "p2p.agent": "Agent",
    "p2p.address": "Address",
    "p2p.sourceSlash": "Source",
    "p2p.actions": "Actions",
    "p2p.viewArtifacts": "View artifacts from this peer",
    "p2p.noPeers": "No peers discovered.",
    "p2p.noArtifacts": "No local artifacts.",
    "p2p.noAudit": "No activity recorded.",
    "p2p.artifactsAvailable": "Available artifacts at this peer",
    "p2p.pull": "Pull",
    "p2p.save": "Save",
    "p2p.refresh": "Refresh",
    "p2p.cleanCache": "Clear Cache",
    "p2p.cleanAll": "Clear All",
    "p2p.scanPeers": "Scan network for peers",
    "p2p.active": "Active",
    "p2p.discovery": "Discovery",
    "p2p.ttl": "TTL (hours)",
    "p2p.seedPercent": "Seed %",
    "p2p.minSeeds": "Min seeds",
    "p2p.tokenMinutes": "Token (min)",
    "p2p.sharedSecret": "Shared Secret (optional)",
    "p2p.sharedSecretHint": "enables /p2p/replicate endpoint authentication",
    "p2p.auditAllActions": "All actions",
    "p2p.auditAllPeers": "All peers",
    "p2p.auditAllStatus": "All statuses",
    "p2p.auditSuccess": "success",
    "p2p.auditError": "error",
    "p2p.loadingData": "Loading P2P data...",
    "p2p.loadError": "Failed to load P2P data: {error}",
    "psadt.title": "Debug — Native Notifications",
    "psadt.subtitle":
      "Test the agent's native tools: cards, toasts, progress, preflight and PowerShell.",
    "psadt.refreshState": "Refresh State",
    "psadt.currentState": "Current State",
    "psadt.moduleTitle": "PSADT Module",
    "psadt.desiredVersion": "Desired version",
    "psadt.source": "Source",
    "psadt.checkModule": "Check Module",
    "psadt.installModule": "Install Module",
    "psadt.themePreview": "Preview Theme",
    "psadt.notificationTitle": "Title",
    "psadt.message": "Message",
    "psadt.severity": "Severity",
    "psadt.mode": "Mode",
    "psadt.layout": "Layout",
    "psadt.emitNotification": "Emit Notification",
    "psadt.close": "Close",
    "psadt.previewHistory": "Preview History",
    "ztc.subtitle":
      "Zero-Touch Config: agents without credentials are provisioned via P2P network",
    "ztc.description":
      "Agents installed with a generic installer (no predefined credentials) discover this agent via P2P network and receive configuration automatically when the feature is active on the server.",
    "ztc.recentEvents": "Recent provisioning events",
    "ztc.noEvents": "No Zero-Touch provisioning events recorded.",
    "ztc.loading": "Loading Zero-Touch provisioning data...",
  },
};

var appLocaleInitPromise = null;
var appTranslationObserver = null;

function normalizeAppLocale(raw) {
  var value = String(raw || "")
    .trim()
    .replace(/_/g, "-")
    .toLowerCase();
  if (!value) return "pt-br";
  if (value.indexOf("en") === 0) return "en-us";
  if (value.indexOf("pt") === 0) return "pt-br";
  return "pt-br";
}

function getAppLocaleTag(locale) {
  return APP_LOCALE_TAGS[normalizeAppLocale(locale)] || "pt-BR";
}

function getAppLocale() {
  var root = typeof document !== "undefined" ? document.documentElement : null;
  return normalizeAppLocale(root && root.lang ? root.lang : "pt-BR");
}

function setDocumentLocale(localeRaw) {
  var normalized = normalizeAppLocale(localeRaw);
  if (typeof document !== "undefined" && document.documentElement) {
    document.documentElement.lang = getAppLocaleTag(normalized);
  }
  return normalized;
}

function detectClientLocale() {
  var candidates = [];
  if (typeof navigator !== "undefined") {
    if (Array.isArray(navigator.languages)) {
      candidates = candidates.concat(navigator.languages);
    }
    candidates.push(navigator.language);
    candidates.push(navigator.userLanguage);
  }
  if (typeof document !== "undefined" && document.documentElement) {
    candidates.push(document.documentElement.lang);
  }

  for (var i = 0; i < candidates.length; i += 1) {
    var normalized = normalizeAppLocale(candidates[i]);
    if (APP_I18N_DICTIONARY[normalized]) {
      return normalized;
    }
  }
  return "pt-br";
}

function translate(key, replacements) {
  var locale = getAppLocale();
  var dict = APP_I18N_DICTIONARY[locale] || APP_I18N_DICTIONARY["pt-br"];
  var template = dict[key];
  if (template === undefined) {
    template = APP_I18N_DICTIONARY["pt-br"][key];
  }
  if (template === undefined) {
    return String(key || "");
  }
  return String(template).replace(
    /\{([a-zA-Z0-9_]+)\}/g,
    function (_match, token) {
      if (
        !replacements ||
        replacements[token] === undefined ||
        replacements[token] === null
      ) {
        return "";
      }
      return String(replacements[token]);
    },
  );
}

function applyTranslations(root) {
  var scope = root || document;
  if (!scope || !scope.querySelectorAll) return;
  var localeTag = getAppLocaleTag(getAppLocale());

  if (
    scope.nodeType === 1 &&
    scope.hasAttribute &&
    scope.hasAttribute("data-app-lang")
  ) {
    scope.setAttribute("lang", localeTag);
  }

  var localeNodes = scope.querySelectorAll("[data-app-lang]");
  for (var n = 0; n < localeNodes.length; n += 1) {
    localeNodes[n].setAttribute("lang", localeTag);
  }

  var textNodes = scope.querySelectorAll("[data-i18n]");
  for (var i = 0; i < textNodes.length; i += 1) {
    var textEl = textNodes[i];
    textEl.textContent = translate(textEl.getAttribute("data-i18n"));
  }

  var titleNodes = scope.querySelectorAll("[data-i18n-title]");
  for (var j = 0; j < titleNodes.length; j += 1) {
    var titleEl = titleNodes[j];
    titleEl.setAttribute(
      "title",
      translate(titleEl.getAttribute("data-i18n-title")),
    );
  }

  var ariaNodes = scope.querySelectorAll("[data-i18n-aria-label]");
  for (var k = 0; k < ariaNodes.length; k += 1) {
    var ariaEl = ariaNodes[k];
    ariaEl.setAttribute(
      "aria-label",
      translate(ariaEl.getAttribute("data-i18n-aria-label")),
    );
  }

  var placeholderNodes = scope.querySelectorAll("[data-i18n-placeholder]");
  for (var m = 0; m < placeholderNodes.length; m += 1) {
    var placeholderEl = placeholderNodes[m];
    placeholderEl.setAttribute(
      "placeholder",
      translate(placeholderEl.getAttribute("data-i18n-placeholder")),
    );
  }

  if (
    (!root || root === document) &&
    typeof window !== "undefined" &&
    typeof window.refreshFilesTranslations === "function"
  ) {
    window.refreshFilesTranslations();
  }
}

function ensureTranslationObserver() {
  if (
    appTranslationObserver ||
    typeof MutationObserver === "undefined" ||
    !document ||
    !document.body
  ) {
    return;
  }

  appTranslationObserver = new MutationObserver(function (mutations) {
    for (var i = 0; i < mutations.length; i += 1) {
      var mutation = mutations[i];
      if (!mutation.addedNodes || !mutation.addedNodes.length) continue;
      for (var j = 0; j < mutation.addedNodes.length; j += 1) {
        var node = mutation.addedNodes[j];
        if (!node || node.nodeType !== 1) continue;
        var hasI18nAttrs =
          node.matches &&
          node.matches(
            "[data-i18n], [data-i18n-title], [data-i18n-aria-label], [data-i18n-placeholder]",
          );
        var hasI18nDescendants =
          node.querySelector &&
          node.querySelector(
            "[data-i18n], [data-i18n-title], [data-i18n-aria-label], [data-i18n-placeholder]",
          );
        if (hasI18nAttrs || hasI18nDescendants) {
          applyTranslations(node);
        }
      }
    }
  });

  appTranslationObserver.observe(document.body, {
    childList: true,
    subtree: true,
  });
}

function initApplicationLocale() {
  if (appLocaleInitPromise) return appLocaleInitPromise;

  appLocaleInitPromise = Promise.resolve().then(function () {
    var fallbackLocale = detectClientLocale();

    if (
      !(
        window.go &&
        window.go.app &&
        window.go.app.App &&
        typeof window.go.app.App.GetPreferredLocale === "function"
      )
    ) {
      setDocumentLocale(fallbackLocale || "pt-BR");
      applyTranslations(document);
      ensureTranslationObserver();
      return getAppLocaleTag(getAppLocale());
    }

    return window.go.app.App.GetPreferredLocale()
      .then(function (locale) {
        setDocumentLocale(locale || fallbackLocale || "pt-BR");
        applyTranslations(document);
        ensureTranslationObserver();
        return getAppLocaleTag(getAppLocale());
      })
      .catch(function () {
        setDocumentLocale(fallbackLocale || "pt-BR");
        applyTranslations(document);
        ensureTranslationObserver();
        return getAppLocaleTag(getAppLocale());
      });
  });

  return appLocaleInitPromise;
}

function debounce(fn, delayMs) {
  var timeoutId;
  return function () {
    var ctx = this;
    var args = arguments;
    clearTimeout(timeoutId);
    timeoutId = setTimeout(function () {
      fn.apply(ctx, args);
    }, delayMs);
  };
}

/**
 * formatDate — função canônica de formatação de data/hora para o locale ativo da aplicação.
 * Aceita string ISO 8601, Date, timestamp Unix (number) ou string legível.
 * Retorna fallback quando o valor é inválido ou ausente.
 *
 * @param {string|number|Date} value - valor de data a formatar
 * @param {string} [fallback='-'] - valor retornado para datas inválidas/ausentes
 * @returns {string}
 */
function formatDate(value, fallback) {
  if (fallback === undefined) fallback = "-";
  if (!value && value !== 0) return fallback;
  var d = value instanceof Date ? value : new Date(value);
  if (isNaN(d.getTime())) return String(value);
  return d.toLocaleString(getAppLocaleTag(getAppLocale()));
}

function getPaginationState(items, currentPage, pageSize) {
  var totalPages = Math.max(1, Math.ceil(items.length / pageSize));
  var validPage = Math.max(1, Math.min(currentPage, totalPages));
  var start = (validPage - 1) * pageSize;
  return { totalPages: totalPages, validPage: validPage, start: start };
}

function escapeHtml(value) {
  return String(value)
    .replaceAll("&", "&amp;")
    .replaceAll("<", "&lt;")
    .replaceAll(">", "&gt;")
    .replaceAll('"', "&quot;")
    .replaceAll("'", "&#039;");
}

function escapeHtmlAttr(value) {
  // B19: backticks eram APAGADOS, corrompendo valores legitimos com crase.
  // Escapa para a entidade correspondente (inofensiva em atributos HTML).
  return escapeHtml(value).replaceAll("`", "&#96;");
}

function syncColorMode() {
  var htmlEl = document.documentElement;
  if (!htmlEl) return;
  var theme = htmlEl.getAttribute("data-theme");
  var mode = theme === "dark" ? "dark" : "light";
  htmlEl.setAttribute("data-color-mode", mode);
}

function normalizeKbScope(scope) {
  var v = String(scope || "")
    .trim()
    .toLowerCase();
  if (v === "global") return "Global";
  if (v === "client") return "Cliente";
  if (v === "site") return "Site";
  return scope || "-";
}

// kbImageSizeStyleAttr converte o tamanho gravado no título do token
// ("w=50%" / "w=420") em style inline. O Markdown não tem atributo de largura e
// HTML cru não é renderizado pelo viewer; o valor é validado (1–100% ou
// 1–4000px) para não permitir CSS arbitrário vindo do conteúdo.
function kbImageSizeStyleAttr(title) {
  var raw = String(title || "").trim();
  if (!raw) return "";
  if (/^w=/i.test(raw)) raw = raw.slice(2).trim();

  var isPercent = raw.charAt(raw.length - 1) === "%";
  var digits = isPercent ? raw.slice(0, -1) : raw;
  if (!/^\d{1,4}$/.test(digits)) return "";

  var amount = parseInt(digits, 10);
  if (isPercent) {
    return amount >= 1 && amount <= 100 ? "width:" + amount + "%" : "";
  }
  return amount >= 1 && amount <= 4000 ? "width:" + amount + "px" : "";
}

function renderInlineMarkdown(text) {
  var html = escapeHtml(text || "");
  // NUL não deve existir no texto (é o sentinela dos code spans).
  html = html.replace(/\u0000/g, "");

  // Code spans PRIMEIRO: dentro de crases o conteúdo é literal. Sem isso um
  // exemplo do próprio token (![alt](kbimage:...)) virava <img> real e ainda
  // disparava o RPC de hidratação (ou um fetch externo, no caso de URL http).
  var codeSpans = [];
  html = html.replace(/`([^`]+)`/g, function (_m, code) {
    codeSpans.push(code);
    return "\u0000kbcode" + (codeSpans.length - 1) + "\u0000";
  });
  // Imagens: ![alt](kbimage:<guid>) são privadas da KB e o Go devolve os bytes
  // como data URL depois (o webview não carrega o token do agente); a classe e o
  // data-kb-image-id permitem a hidratação em app-knowledge.js. Já
  // ![alt](http...) vira <img> normal. Roda ANTES das regras de
  // código/negrito/itálico/links para o alt não receber tags HTML.
  //
  // O alt capturado JÁ veio escapado pelo escapeHtml acima — NÃO usar
  // escapeHtmlAttr nele (duplicaria &/< e corromperia o texto); só os valores
  // derivados do atributo (id/src) passam por escapeHtmlAttr.
  var kbImageGuidRe =
    /^[0-9a-fA-F]{8}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{12}$/;
  html = html.replace(/!\[([^\]]*)\]\(([^)]+)\)/g, function (m, alt, rawUrl) {
    var url = String(rawUrl || "").trim();

    // Título opcional do Markdown (tamanho): kbimage:<id> "w=50%". O texto JÁ
    // passou por escapeHtml no topo da função, então as aspas chegam como
    // &quot; (duplas) ou &#039; (simples) — sem tratar as entidades o título
    // ficaria colado no id e o token cairia na regra de link.
    var title = "";
    var titleMatch = url.match(
      /\s+(?:&quot;([\s\S]*?)&quot;|&#039;([\s\S]*?)&#039;)\s*$/,
    );
    if (titleMatch) {
      title = String(
        titleMatch[1] !== undefined ? titleMatch[1] : titleMatch[2] || "",
      );
      url = url.slice(0, titleMatch.index).trim();
    }
    var sizeStyle = kbImageSizeStyleAttr(title);
    var styleAttr = sizeStyle ? ' style="' + sizeStyle + '"' : "";
    // O alt é escrito num atributo ANTES das regras de negrito/itálico: escapar
    // * e _ como entidades impede que "a*b*c" vire tags dentro do atributo.
    alt = String(alt || "").replace(/\*/g, "&#42;").replace(/_/g, "&#95;");

    if (url.slice(0, 8).toLowerCase() === "kbimage:") {
      var id = url.slice(8).trim();
      if (!kbImageGuidRe.test(id)) {
        // Token inválido (editado à mão): mostra literalmente em vez de virar um
        // link "#" sem sentido. Os colchetes viram entidades para a regra de
        // links logo abaixo não capturar o texto.
        // Escapa também os colchetes do "id" para a regra de links não capturar
        // um trecho do token malformado (ex.: kbimage:[x](http://…)).
        var safeId = id.replace(/\[/g, "&#91;").replace(/\]/g, "&#93;");
        return "!&#91;" + alt + "&#93;(kbimage:" + safeId + ")";
      }
      return (
        '<img class="kb-inline-image" data-kb-image-id="' +
        escapeHtmlAttr(id) +
        '" alt="' +
        alt +
        '"' +
        styleAttr +
        ">"
      );
    }
    if (/^https?:\/\//i.test(url)) {
      // A url JÁ veio escapada pelo escapeHtml do topo da função. Aplicar
      // escapeHtmlAttr de novo transformaria "&amp;" em "&amp;amp;" e o browser
      // decodificaria para o literal "&amp;" — quebrando query string
      // (ex.: ?x=1&y=2 chegaria como amp;y=2). Só o alt/id novos são escapados.
      return (
        '<img class="md-inline-image" src="' +
        url +
        '" alt="' +
        alt +
        '"' +
        styleAttr +
        ' loading="lazy">'
      );
    }
    return m;
  });
  html = html.replace(/\*\*([^*]+)\*\*/g, "<strong>$1</strong>");
  html = html.replace(/\*([^*]+)\*/g, "<em>$1</em>");
  html = html.replace(/\[([^\]]+)\]\(([^)]+)\)/g, function (_m, label, rawUrl) {
    var href = String(rawUrl || "").trim();
    var safeHref = "#";
    if (/^https?:\/\//i.test(href) || /^mailto:/i.test(href)) {
      safeHref = href;
    }
    return (
      '<a href="' +
      escapeHtmlAttr(safeHref) +
      '" target="_blank" rel="noopener noreferrer">' +
      label +
      "</a>"
    );
  });

  // Restaura os code spans capturados no topo (conteúdo literal, sem regras).
  html = html.replace(/\u0000kbcode(\d+)\u0000/g, function (_m, idx) {
    return "<code>" + (codeSpans[Number(idx)] || "") + "</code>";
  });

  return html;
}

function splitMarkdownTableRow(line) {
  var raw = String(line || "").trim();
  if (raw.startsWith("|")) raw = raw.slice(1);
  if (raw.endsWith("|")) raw = raw.slice(0, -1);
  return raw.split("|").map(function (c) {
    return c.trim();
  });
}

function isMarkdownTableSeparator(line) {
  var raw = String(line || "").trim();
  if (!raw.includes("|")) return false;
  if (raw.startsWith("|")) raw = raw.slice(1);
  if (raw.endsWith("|")) raw = raw.slice(0, -1);
  var cells = raw.split("|").map(function (c) {
    return c.trim();
  });
  if (!cells.length) return false;
  for (var i = 0; i < cells.length; i++) {
    if (!/^:?-{3,}:?$/.test(cells[i])) return false;
  }
  return true;
}

function getTableAlignments(separatorLine) {
  var raw = String(separatorLine || "").trim();
  if (raw.startsWith("|")) raw = raw.slice(1);
  if (raw.endsWith("|")) raw = raw.slice(0, -1);
  var cells = raw.split("|").map(function (c) {
    return c.trim();
  });
  return cells.map(function (c) {
    var left = c.startsWith(":");
    var right = c.endsWith(":");
    if (left && right) return "center";
    if (right) return "right";
    if (left) return "left";
    return "";
  });
}

function escapeRegExp(text) {
  return String(text).replace(/[.*+?^${}()|[\]\\]/g, "\\$&");
}

function applySyntaxToken(html, regex, klass) {
  return html.replace(regex, function (m) {
    return '<span class="' + klass + '">' + m + "</span>";
  });
}

function highlightCodeBasic(code, lang) {
  var normalizedLang = String(lang || "")
    .trim()
    .toLowerCase();
  var html = escapeHtml(code || "");

  html = applySyntaxToken(
    html,
    /("(?:\\.|[^"\\])*"|'(?:\\.|[^'\\])*')/g,
    "kb-syntax-str",
  );
  html = applySyntaxToken(html, /\b\d+(?:\.\d+)?\b/g, "kb-syntax-num");

  if (normalizedLang === "json") {
    html = applySyntaxToken(html, /"([^"\\]|\\.)*"(?=\s*:)/g, "kb-syntax-key");
    html = applySyntaxToken(html, /\b(true|false|null)\b/g, "kb-syntax-kw");
    return html;
  }

  if (
    normalizedLang === "bash" ||
    normalizedLang === "sh" ||
    normalizedLang === "powershell" ||
    normalizedLang === "ps1"
  ) {
    html = applySyntaxToken(html, /#[^\n]*/g, "kb-syntax-com");
    html = applySyntaxToken(
      html,
      /\b(if|then|else|fi|for|do|done|while|case|esac|function|return|exit)\b/g,
      "kb-syntax-kw",
    );
    return html;
  }

  html = applySyntaxToken(html, /\/\/[^\n]*/g, "kb-syntax-com");
  html = applySyntaxToken(
    html,
    /\b(func|function|return|if|else|switch|case|default|for|range|break|continue|const|let|var|type|struct|interface|map|chan|package|import|try|catch|throw|new|class|public|private|protected|static|async|await|nil|true|false)\b/g,
    "kb-syntax-kw",
  );

  if (normalizedLang === "go") {
    var goTypes = [
      "string",
      "int",
      "int64",
      "float64",
      "bool",
      "byte",
      "rune",
      "error",
      "any",
    ];
    var goPattern = new RegExp(
      "\\b(" + goTypes.map(escapeRegExp).join("|") + ")\\b",
      "g",
    );
    html = applySyntaxToken(html, goPattern, "kb-syntax-typ");
  }

  return html;
}

function renderMarkdown(markdown) {
  var lines = String(markdown || "")
    .replace(/\r\n/g, "\n")
    .split("\n");
  var html = [];
  html.push('<div class="md-content">');
  var inCode = false;
  var inCodeLang = "";
  var codeLines = [];
  var paragraph = [];
  var listType = "";

  function flushParagraph() {
    if (!paragraph.length) return;
    html.push("<p>" + renderInlineMarkdown(paragraph.join(" ")) + "</p>");
    paragraph = [];
  }

  function closeList() {
    if (!listType) return;
    html.push("</" + listType + ">");
    listType = "";
  }

  function renderCodeBlock(lines, fenceLang) {
    var lang = String(fenceLang || "").trim();
    var className = lang
      ? ' class="language-' + escapeHtmlAttr(lang.toLowerCase()) + '"'
      : "";
    var highlighted = highlightCodeBasic(lines.join("\n"), lang);
    return "<pre><code" + className + ">" + highlighted + "</code></pre>";
  }

  for (var i = 0; i < lines.length; i++) {
    var line = lines[i];
    var trimmed = line.trim();

    if (trimmed.startsWith("```")) {
      flushParagraph();
      closeList();
      if (!inCode) {
        inCode = true;
        var fenceInfo = trimmed.slice(3).trim();
        inCodeLang = fenceInfo ? fenceInfo.split(/\s+/)[0] : "";
        codeLines = [];
      } else {
        html.push(renderCodeBlock(codeLines, inCodeLang));
        inCode = false;
        inCodeLang = "";
      }
      continue;
    }

    if (inCode) {
      codeLines.push(line);
      continue;
    }

    if (!trimmed) {
      flushParagraph();
      closeList();
      continue;
    }

    var heading = trimmed.match(/^(#{1,6})\s*(.+)$/);
    if (heading) {
      flushParagraph();
      closeList();
      var level = heading[1].length;
      html.push(
        "<h" +
          level +
          ">" +
          renderInlineMarkdown(heading[2]) +
          "</h" +
          level +
          ">",
      );
      continue;
    }

    if (
      trimmed.includes("|") &&
      i + 1 < lines.length &&
      isMarkdownTableSeparator(lines[i + 1])
    ) {
      flushParagraph();
      closeList();

      var headers = splitMarkdownTableRow(trimmed);
      var alignments = getTableAlignments(lines[i + 1]);
      html.push(
        '<div class="kb-table-wrap"><table class="kb-markdown-table"><thead><tr>',
      );
      for (var h = 0; h < headers.length; h++) {
        var hAlign = alignments[h]
          ? ' style="text-align:' + alignments[h] + '"'
          : "";
        html.push(
          "<th" + hAlign + ">" + renderInlineMarkdown(headers[h]) + "</th>",
        );
      }
      html.push("</tr></thead><tbody>");

      i += 2;
      for (; i < lines.length; i++) {
        var rowTrimmed = String(lines[i] || "").trim();
        if (!rowTrimmed || !rowTrimmed.includes("|")) {
          i -= 1;
          break;
        }
        var rowCells = splitMarkdownTableRow(rowTrimmed);
        html.push("<tr>");
        for (var c = 0; c < headers.length; c++) {
          var cell = c < rowCells.length ? rowCells[c] : "";
          var align = alignments[c]
            ? ' style="text-align:' + alignments[c] + '"'
            : "";
          html.push("<td" + align + ">" + renderInlineMarkdown(cell) + "</td>");
        }
        html.push("</tr>");
      }
      html.push("</tbody></table></div>");
      continue;
    }

    var unordered = trimmed.match(/^[-*]\s+(.+)$/);
    if (unordered) {
      flushParagraph();
      if (listType !== "ul") {
        closeList();
        listType = "ul";
        html.push("<ul>");
      }
      html.push("<li>" + renderInlineMarkdown(unordered[1]) + "</li>");
      continue;
    }

    var ordered = trimmed.match(/^\d+\.\s+(.+)$/);
    if (ordered) {
      flushParagraph();
      if (listType !== "ol") {
        closeList();
        listType = "ol";
        html.push("<ol>");
      }
      html.push("<li>" + renderInlineMarkdown(ordered[1]) + "</li>");
      continue;
    }

    closeList();
    paragraph.push(trimmed);
  }

  if (inCode) {
    html.push(renderCodeBlock(codeLines, inCodeLang));
  }
  flushParagraph();
  closeList();

  html.push("</div>");
  return html.join("");
}

function buildKnowledgeMeta(article) {
  var parts = [];
  if (article.category)
    parts.push(
      '<span class="kb-meta-cat">' + escapeHtml(article.category) + "</span>",
    );
  if (article.scope) {
    var s = normalizeKbScope(article.scope);
    if (s && s !== "-")
      parts.push("<span>Escopo: " + escapeHtml(s) + "</span>");
  }
  if (article.author)
    parts.push("<span>Autor: " + escapeHtml(article.author) + "</span>");
  if (article.difficulty)
    parts.push("<span>Nivel: " + escapeHtml(article.difficulty) + "</span>");
  if (article.readTimeMin)
    parts.push(
      "<span>Leitura: " +
        escapeHtml(String(article.readTimeMin)) +
        " min</span>",
    );
  if (article.updatedAt)
    parts.push(
      "<span>Atualizado: " +
        escapeHtml(formatDate(article.updatedAt, "-")) +
        "</span>",
    );
  // Status/versão (AgentKnowledgeArticleDto): hoje só Published chega ao
  // agent, mas exibimos a versão (v{n}) e qualquer status != Published.
  if (article.status && String(article.status).toLowerCase() !== "published")
    parts.push(
      '<span class="kb-meta-status">Status: ' +
        escapeHtml(String(article.status)) +
        "</span>",
    );
  var kbVersion = Number(article.currentVersionNumber || 0);
  if (kbVersion > 0)
    parts.push(
      "<span>Versão: v" + escapeHtml(String(kbVersion)) + "</span>",
    );
  return parts.join("");
}

function getDiskUsagePercent(disk) {
  if (!disk.freeKnown) return null;
  var size = Number(disk.sizeGB || 0);
  var free = Number(disk.freeGB || 0);
  if (!Number.isFinite(size) || size <= 0) return 0;
  var used = Math.max(0, size - free);
  var pct = Math.round((used / size) * 100);
  return Math.min(100, Math.max(0, pct));
}

function renderDiskUsageBar(disk) {
  var usage = getDiskUsagePercent(disk);
  if (usage === null) return "";
  return (
    '<div class="disk-bar"><span style="width: ' +
    escapeHtmlAttr(String(usage)) +
    '%"></span></div>'
  );
}

function renderDiskUsageLabel(disk) {
  var usage = getDiskUsagePercent(disk);
  if (usage === null) return "Uso: indisponivel";
  var freePct = 100 - usage;
  return "Uso: " + usage + "% | Livre: " + freePct + "%";
}

function renderDiskOccupiedGB(disk) {
  if (!disk.freeKnown) return "indisponivel";
  var size = Number(disk.sizeGB || 0);
  var free = Number(disk.freeGB || 0);
  if (!Number.isFinite(size) || !Number.isFinite(free) || size <= 0)
    return "indisponivel";
  var occupied = Math.max(0, size - free);
  return occupied.toFixed(2) + " GB";
}

// B14: valida cor CSS vinda do servidor antes de injetar em style inline.
// escapeHtml neutraliza aspas/tags mas NAO neutraliza ; e : - um
// workflowState.color malicioso podia encadear declaracoes de estilo.
// Aceita apenas hex #rgb/#rgba e rgb()/rgba() numericos; caso contrario
// retorna o fallback.
function safeCssColor(value, fallback) {
  var v = String(value || "").trim();
  if (/^#[0-9a-fA-F]{3,8}$/.test(v)) {
    return v;
  }
  if (/^rgba?\(\s*\d{1,3}\s*,\s*\d{1,3}\s*,\s*\d{1,3}\s*(,\s*(0|1|0?\.\d+)\s*)?\)$/.test(v)) {
    return v;
  }
  return fallback || "";
}

// B14: monta o style inline do badge de status apenas com cor validada.
// Retorna string vazia quando a cor e invalida (badge fica com estilo padrao).
function safeStatusBadgeStyle(color) {
  var c = safeCssColor(color);
  if (!c) return '';
  // color-mix aceita hex E rgb(); concatenar "20" no fim quebrava o rgb().
  return ' style="background:color-mix(in srgb, ' + c + ' 14%, transparent);color:' + c + '"';
}
