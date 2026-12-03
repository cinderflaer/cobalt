#include "bridge.h"
#include <stdlib.h>
#include <string.h>
#include <stdio.h>

/* Go-exported callbacks (implemented in callbacks.go) */
extern void cobaltOnActivate(int64_t app_id);
extern void cobaltOnAction(int64_t app_id, int action, int64_t arg1, char *arg2);
extern int  cobaltOnKeyPressed(int64_t app_id, unsigned int keyval, unsigned int state);
extern char *cobaltOnURISchemeRequest(int64_t app_id, char *uri);
extern void cobaltOnWebViewEvent(int64_t app_id, int64_t tab_id, int event, char *str_val, double num_val);
extern GtkWidget *cobaltOnWebViewCreate(int64_t app_id, int64_t parent_tab_id, char *target_uri);
extern int  cobaltOnDecideNavigation(int64_t app_id, int64_t tab_id, char *target_uri);
extern int  cobaltOnTick(int64_t app_id);
extern void cobaltOnIdle(int64_t app_id, int op);

typedef struct {
    int64_t app_id;
    int     action;
    int64_t arg1;
    char   *arg2;
} ActionData;

static void action_data_free(gpointer data, GClosure *closure) {
    (void)closure;
    ActionData *ad = (ActionData *)data;
    if (ad) {
        g_free(ad->arg2);
        g_free(ad);
    }
}

static void on_button_clicked_action(GtkButton *btn, gpointer user_data) {
    (void)btn;
    ActionData *ad = (ActionData *)user_data;
    if (!ad) return;
    cobaltOnAction(ad->app_id, ad->action, ad->arg1, ad->arg2);
}

static void connect_button_action(GtkWidget *btn, int64_t app_id, int action, int64_t arg1, const char *arg2) {
    ActionData *ad = g_new0(ActionData, 1);
    ad->app_id = app_id;
    ad->action = action;
    ad->arg1 = arg1;
    ad->arg2 = arg2 ? g_strdup(arg2) : NULL;
    g_signal_connect_data(btn, "clicked", G_CALLBACK(on_button_clicked_action), ad, action_data_free, 0);
}

static gboolean on_switch_state_set(GtkSwitch *sw, gboolean state, gpointer user_data) {
    (void)sw;
    ActionData *ad = (ActionData *)user_data;
    if (!ad) return FALSE;
    cobaltOnAction(ad->app_id, ad->action, state ? 1 : 0, ad->arg2);
    return FALSE;
}

static void on_omnibox_activate(GtkEntry *entry, gpointer user_data) {
    int64_t app_id = (int64_t)(intptr_t)user_data;
    const char *text = gtk_editable_get_text(GTK_EDITABLE(entry));
    cobaltOnAction(app_id, COBALT_ACT_OMNIBOX_ACTIVATE, 0, (char *)(text ? text : ""));
}

static gboolean select_all_idle(gpointer user_data) {
    GtkWidget *entry = GTK_WIDGET(user_data);
    if (GTK_IS_EDITABLE(entry) && gtk_widget_has_focus(entry)) {
        gtk_editable_select_region(GTK_EDITABLE(entry), 0, -1);
    }
    g_object_unref(entry);
    return G_SOURCE_REMOVE;
}

static void on_omnibox_focus_enter(GtkEventControllerFocus *ctrl, gpointer user_data) {
    int64_t app_id = (int64_t)(intptr_t)user_data;
    cobaltOnAction(app_id, COBALT_ACT_OMNIBOX_FOCUS_IN, 0, NULL);
    GtkWidget *entry = gtk_event_controller_get_widget(GTK_EVENT_CONTROLLER(ctrl));
    if (entry && GTK_IS_EDITABLE(entry)) {
        g_object_ref(entry);
        g_idle_add(select_all_idle, entry);
    }
}

static void on_omnibox_focus_leave(GtkEventControllerFocus *ctrl, gpointer user_data) {
    (void)ctrl;
    int64_t app_id = (int64_t)(intptr_t)user_data;
    cobaltOnAction(app_id, COBALT_ACT_OMNIBOX_FOCUS_OUT, 0, NULL);
}

static gboolean on_window_key_pressed(GtkEventControllerKey *ctrl, guint keyval,
                                      guint keycode, GdkModifierType state, gpointer user_data) {
    (void)ctrl;
    (void)keycode;
    int64_t app_id = (int64_t)(intptr_t)user_data;
    return cobaltOnKeyPressed(app_id, (unsigned int)keyval, (unsigned int)state) ? TRUE : FALSE;
}

static gboolean on_tick_callback(gpointer user_data) {
    int64_t app_id = (int64_t)(intptr_t)user_data;
    return cobaltOnTick(app_id) ? G_SOURCE_CONTINUE : G_SOURCE_REMOVE;
}

static void on_window_destroy(GtkWidget *w, gpointer user_data) {
    (void)w;
    CobaltShell *shell = (CobaltShell *)user_data;
    if (shell && shell->tick_source_id != 0) {
        g_source_remove(shell->tick_source_id);
        shell->tick_source_id = 0;
    }
}

typedef struct {
    int64_t app_id;
    int     op;
} IdleData;

static gboolean on_idle_callback(gpointer user_data) {
    IdleData *id = (IdleData *)user_data;
    if (id) {
        cobaltOnIdle(id->app_id, id->op);
        g_free(id);
    }
    return G_SOURCE_REMOVE;
}

void cobalt_schedule_idle(int64_t app_id, int op) {
    IdleData *id = g_new0(IdleData, 1);
    id->app_id = app_id;
    id->op = op;
    g_idle_add(on_idle_callback, id);
}

static void on_gtk_app_activate(GtkApplication *app, gpointer user_data) {
    (void)app;
    int64_t app_id = (int64_t)(intptr_t)user_data;
    cobaltOnActivate(app_id);
}

int cobalt_run_gtk_app(int64_t app_id, CobaltShell *shell) {
    shell->gtk_app = gtk_application_new("dev.cobalt.Browser", G_APPLICATION_NON_UNIQUE);
    g_signal_connect(shell->gtk_app, "activate", G_CALLBACK(on_gtk_app_activate), (gpointer)(intptr_t)app_id);
    int status = g_application_run(G_APPLICATION(shell->gtk_app), 0, NULL);
    cobalt_shell_destroy(shell);
    g_clear_object(&shell->gtk_app);
    return status;
}

void cobalt_quit_app(CobaltShell *shell) {
    if (shell && shell->gtk_app) {
        g_application_quit(G_APPLICATION(shell->gtk_app));
    }
}

void cobalt_shell_destroy(CobaltShell *shell) {
    if (!shell) return;
    if (shell->tick_source_id != 0) {
        g_source_remove(shell->tick_source_id);
        shell->tick_source_id = 0;
    }
    g_clear_object(&shell->network_session);
    g_clear_object(&shell->web_context);
}

static void on_cobalt_uri_scheme(WebKitURISchemeRequest *request, gpointer user_data) {
    int64_t app_id = (int64_t)(intptr_t)user_data;
    const char *uri = webkit_uri_scheme_request_get_uri(request);
    char *html_str = cobaltOnURISchemeRequest(app_id, (char *)(uri ? uri : "cobalt://home"));
    if (!html_str) {
        html_str = strdup("<!doctype html><html><body></body></html>");
    }
    gssize len = (gssize)strlen(html_str);
    GInputStream *stream = g_memory_input_stream_new_from_data(html_str, len, free);
    webkit_uri_scheme_request_finish(request, stream, len, "text/html; charset=utf-8");
    g_object_unref(stream);
}

void cobalt_shell_build(int64_t app_id, CobaltShell *shell, const char *css,
                        const char *proxy_url, int width, int height) {
    /* Apply custom Wayland translucent frosted-glass CSS */
    GtkCssProvider *provider = gtk_css_provider_new();
    gtk_css_provider_load_from_string(provider, css ? css : "");
    GdkDisplay *display = gdk_display_get_default();
    if (display) {
        gtk_style_context_add_provider_for_display(
            display,
            GTK_STYLE_PROVIDER(provider),
            GTK_STYLE_PROVIDER_PRIORITY_USER
        );
    }
    g_object_unref(provider);

    /* Dedicated WebKitWebContext with custom cobalt:// URI scheme */
    shell->web_context = webkit_web_context_new();
    WebKitSecurityManager *sec = webkit_web_context_get_security_manager(shell->web_context);
    if (sec) {
        webkit_security_manager_register_uri_scheme_as_secure(sec, "cobalt");
        webkit_security_manager_register_uri_scheme_as_display_isolated(sec, "cobalt");
        webkit_security_manager_register_uri_scheme_as_no_access(sec, "cobalt");
    }
    webkit_web_context_register_uri_scheme(
        shell->web_context,
        "cobalt",
        on_cobalt_uri_scheme,
        (gpointer)(intptr_t)app_id,
        NULL
    );

    /* Dedicated ephemeral WebKitNetworkSession with ITP + optional Cobalt local proxy */
    shell->network_session = webkit_network_session_new_ephemeral();
    webkit_network_session_set_itp_enabled(shell->network_session, TRUE);
    if (proxy_url && proxy_url[0] != '\0') {
        const char *ignore_hosts[] = { "localhost", "127.0.0.1", "::1", NULL };
        WebKitNetworkProxySettings *ps = webkit_network_proxy_settings_new(proxy_url, ignore_hosts);
        webkit_network_session_set_proxy_settings(
            shell->network_session,
            WEBKIT_NETWORK_PROXY_MODE_CUSTOM,
            ps
        );
        webkit_network_proxy_settings_free(ps);
        webkit_network_session_set_tls_errors_policy(
            shell->network_session,
            WEBKIT_TLS_ERRORS_POLICY_IGNORE
        );
    }

    /* Main Wayland ARGB transparent window */
    shell->window = gtk_application_window_new(shell->gtk_app);
    gtk_window_set_title(GTK_WINDOW(shell->window), "Cobalt");
    gtk_window_set_default_size(GTK_WINDOW(shell->window), width > 0 ? width : 1280, height > 0 ? height : 840);
    gtk_window_set_decorated(GTK_WINDOW(shell->window), FALSE);
    gtk_widget_add_css_class(shell->window, "cobalt-window");

    /* Global keyboard shortcuts */
    GtkEventController *key_ctrl = gtk_event_controller_key_new();
    gtk_event_controller_set_propagation_phase(key_ctrl, GTK_PHASE_CAPTURE);
    g_signal_connect(key_ctrl, "key-pressed", G_CALLBACK(on_window_key_pressed), (gpointer)(intptr_t)app_id);
    gtk_widget_add_controller(shell->window, key_ctrl);

    /* Root horizontal layout: [Collapsed Rail | Left Sidebar | Viewport Frame] */
    shell->root_box = gtk_box_new(GTK_ORIENTATION_HORIZONTAL, 0);
    gtk_widget_add_css_class(shell->root_box, "cobalt-root");
    gtk_window_set_child(GTK_WINDOW(shell->window), shell->root_box);

    /* Collapsed sidebar rail (hidden when sidebar is open) */
    shell->collapsed_rail = gtk_box_new(GTK_ORIENTATION_VERTICAL, 4);
    gtk_widget_add_css_class(shell->collapsed_rail, "cobalt-collapsed-rail");
    gtk_widget_set_visible(shell->collapsed_rail, FALSE);
    shell->btn_expand_sidebar = gtk_button_new();
    gtk_widget_add_css_class(shell->btn_expand_sidebar, "cobalt-icon-btn");
    gtk_widget_set_tooltip_text(shell->btn_expand_sidebar, "Show Sidebar (Ctrl+B)");
    connect_button_action(shell->btn_expand_sidebar, app_id, COBALT_ACT_TOGGLE_SIDEBAR, 0, NULL);
    gtk_box_append(GTK_BOX(shell->collapsed_rail), shell->btn_expand_sidebar);
    gtk_box_append(GTK_BOX(shell->root_box), shell->collapsed_rail);

    /* Left Sidebar (216px wide, transparent inheriting frosted window) */
    shell->sidebar_box = gtk_box_new(GTK_ORIENTATION_VERTICAL, 0);
    gtk_widget_add_css_class(shell->sidebar_box, "cobalt-sidebar");
    gtk_widget_set_size_request(shell->sidebar_box, 216, -1);
    gtk_widget_set_hexpand(shell->sidebar_box, FALSE);
    gtk_widget_set_vexpand(shell->sidebar_box, TRUE);
    gtk_box_append(GTK_BOX(shell->root_box), shell->sidebar_box);

    /* Top Navigation Row (draggable window handle in empty space) */
    GtkWidget *nav_handle = gtk_window_handle_new();
    GtkWidget *nav_row = gtk_box_new(GTK_ORIENTATION_HORIZONTAL, 4);
    gtk_widget_add_css_class(nav_row, "cobalt-nav-row");
    gtk_window_handle_set_child(GTK_WINDOW_HANDLE(nav_handle), nav_row);

    shell->btn_sidebar = gtk_button_new();
    gtk_widget_add_css_class(shell->btn_sidebar, "cobalt-icon-btn");
    gtk_widget_set_tooltip_text(shell->btn_sidebar, "Toggle Sidebar (Ctrl+B)");
    connect_button_action(shell->btn_sidebar, app_id, COBALT_ACT_TOGGLE_SIDEBAR, 0, NULL);

    GtkWidget *nav_spacer = gtk_box_new(GTK_ORIENTATION_HORIZONTAL, 0);
    gtk_widget_set_hexpand(nav_spacer, TRUE);

    shell->btn_back = gtk_button_new();
    gtk_widget_add_css_class(shell->btn_back, "cobalt-icon-btn");
    gtk_widget_set_tooltip_text(shell->btn_back, "Back (Alt+Left)");
    connect_button_action(shell->btn_back, app_id, COBALT_ACT_BACK, 0, NULL);

    shell->btn_forward = gtk_button_new();
    gtk_widget_add_css_class(shell->btn_forward, "cobalt-icon-btn");
    gtk_widget_set_tooltip_text(shell->btn_forward, "Forward (Alt+Right)");
    connect_button_action(shell->btn_forward, app_id, COBALT_ACT_FORWARD, 0, NULL);

    shell->btn_reload = gtk_button_new();
    gtk_widget_add_css_class(shell->btn_reload, "cobalt-icon-btn");
    gtk_widget_set_tooltip_text(shell->btn_reload, "Reload (Ctrl+R)");
    shell->img_reload = gtk_image_new();
    gtk_button_set_child(GTK_BUTTON(shell->btn_reload), shell->img_reload);
    connect_button_action(shell->btn_reload, app_id, COBALT_ACT_RELOAD_OR_STOP, 0, NULL);

    gtk_box_append(GTK_BOX(nav_row), shell->btn_sidebar);
    gtk_box_append(GTK_BOX(nav_row), nav_spacer);
    gtk_box_append(GTK_BOX(nav_row), shell->btn_back);
    gtk_box_append(GTK_BOX(nav_row), shell->btn_forward);
    gtk_box_append(GTK_BOX(nav_row), shell->btn_reload);
    gtk_box_append(GTK_BOX(shell->sidebar_box), nav_handle);

    /* Slim Rounded Domain-Only Omnibox */
    shell->omnibox = gtk_entry_new();
    gtk_widget_add_css_class(shell->omnibox, "cobalt-omnibox");
    gtk_entry_set_placeholder_text(GTK_ENTRY(shell->omnibox), "Search or URL");
    g_signal_connect(shell->omnibox, "activate", G_CALLBACK(on_omnibox_activate), (gpointer)(intptr_t)app_id);

    GtkEventController *focus_ctrl = gtk_event_controller_focus_new();
    g_signal_connect(focus_ctrl, "enter", G_CALLBACK(on_omnibox_focus_enter), (gpointer)(intptr_t)app_id);
    g_signal_connect(focus_ctrl, "leave", G_CALLBACK(on_omnibox_focus_leave), (gpointer)(intptr_t)app_id);
    gtk_widget_add_controller(shell->omnibox, focus_ctrl);
    gtk_box_append(GTK_BOX(shell->sidebar_box), shell->omnibox);

    /* Pinned Tabs 3-column icon grid (hidden when 0 pins!) */
    shell->pin_grid = gtk_flow_box_new();
    gtk_widget_add_css_class(shell->pin_grid, "cobalt-pin-grid");
    gtk_flow_box_set_selection_mode(GTK_FLOW_BOX(shell->pin_grid), GTK_SELECTION_NONE);
    gtk_flow_box_set_homogeneous(GTK_FLOW_BOX(shell->pin_grid), TRUE);
    gtk_flow_box_set_min_children_per_line(GTK_FLOW_BOX(shell->pin_grid), 3);
    gtk_flow_box_set_max_children_per_line(GTK_FLOW_BOX(shell->pin_grid), 3);
    gtk_flow_box_set_column_spacing(GTK_FLOW_BOX(shell->pin_grid), 6);
    gtk_flow_box_set_row_spacing(GTK_FLOW_BOX(shell->pin_grid), 6);
    gtk_widget_set_visible(shell->pin_grid, FALSE);
    gtk_box_append(GTK_BOX(shell->sidebar_box), shell->pin_grid);

    shell->pin_divider = gtk_box_new(GTK_ORIENTATION_HORIZONTAL, 0);
    gtk_widget_add_css_class(shell->pin_divider, "cobalt-divider");
    gtk_widget_set_visible(shell->pin_divider, FALSE);
    gtk_box_append(GTK_BOX(shell->sidebar_box), shell->pin_divider);

    /* Scrollable Vertical Tab List + New Tab button */
    GtkWidget *tabs_scroll = gtk_scrolled_window_new();
    gtk_widget_add_css_class(tabs_scroll, "cobalt-tabs-scroll");
    gtk_scrolled_window_set_policy(GTK_SCROLLED_WINDOW(tabs_scroll), GTK_POLICY_NEVER, GTK_POLICY_AUTOMATIC);
    gtk_widget_set_vexpand(tabs_scroll, TRUE);
    gtk_widget_set_hexpand(tabs_scroll, TRUE);

    GtkWidget *tabs_container = gtk_box_new(GTK_ORIENTATION_VERTICAL, 0);
    shell->tab_list_box = gtk_box_new(GTK_ORIENTATION_VERTICAL, 0);
    gtk_box_append(GTK_BOX(tabs_container), shell->tab_list_box);

    shell->btn_new_tab = gtk_button_new();
    gtk_widget_add_css_class(shell->btn_new_tab, "cobalt-new-tab");
    gtk_widget_set_tooltip_text(shell->btn_new_tab, "New Tab (Ctrl+T)");
    connect_button_action(shell->btn_new_tab, app_id, COBALT_ACT_NEW_TAB, 0, NULL);
    gtk_box_append(GTK_BOX(tabs_container), shell->btn_new_tab);

    gtk_scrolled_window_set_child(GTK_SCROLLED_WINDOW(tabs_scroll), tabs_container);
    gtk_box_append(GTK_BOX(shell->sidebar_box), tabs_scroll);

    /* Always-Accessible Bottom Icon Dock (36px tall) */
    GtkWidget *dock = gtk_box_new(GTK_ORIENTATION_HORIZONTAL, 4);
    gtk_widget_add_css_class(dock, "cobalt-bottom-dock");
    gtk_widget_set_size_request(dock, -1, 36);

    /* Poisoning Shield + subtle cyan active dot */
    shell->dock_poison_btn = gtk_button_new();
    gtk_widget_add_css_class(shell->dock_poison_btn, "cobalt-dock-btn");
    gtk_widget_set_tooltip_text(shell->dock_poison_btn, "Data Poisoning (Ctrl+Shift+P)");
    connect_button_action(shell->dock_poison_btn, app_id, COBALT_ACT_TOGGLE_POISON_DRAWER, 0, NULL);

    /* Mods Cube */
    shell->dock_mods_btn = gtk_button_new();
    gtk_widget_add_css_class(shell->dock_mods_btn, "cobalt-dock-btn");
    gtk_widget_set_tooltip_text(shell->dock_mods_btn, "Mods Manager (Ctrl+Shift+M)");
    connect_button_action(shell->dock_mods_btn, app_id, COBALT_ACT_TOGGLE_MODS_DRAWER, 0, NULL);

    GtkWidget *dock_spacer = gtk_box_new(GTK_ORIENTATION_HORIZONTAL, 0);
    gtk_widget_set_hexpand(dock_spacer, TRUE);

    /* Speed / Firefox 133 button */
    shell->dock_speed_btn = gtk_button_new();
    gtk_widget_add_css_class(shell->dock_speed_btn, "cobalt-dock-btn");
    gtk_widget_set_tooltip_text(shell->dock_speed_btn, "About Cobalt & Firefox 133 Identity");
    connect_button_action(shell->dock_speed_btn, app_id, COBALT_ACT_OPEN_ABOUT, 0, NULL);

    gtk_box_append(GTK_BOX(dock), shell->dock_poison_btn);
    gtk_box_append(GTK_BOX(dock), shell->dock_mods_btn);
    gtk_box_append(GTK_BOX(dock), dock_spacer);
    gtk_box_append(GTK_BOX(dock), shell->dock_speed_btn);
    gtk_box_append(GTK_BOX(shell->sidebar_box), dock);

    /* Main Viewport Frame with rounded corners + GtkOverlay for LEFT-SIDE Slide-Over Drawer */
    shell->viewport_frame = gtk_box_new(GTK_ORIENTATION_VERTICAL, 0);
    gtk_widget_add_css_class(shell->viewport_frame, "cobalt-viewport-frame");
    gtk_widget_set_overflow(shell->viewport_frame, GTK_OVERFLOW_HIDDEN);
    gtk_widget_set_hexpand(shell->viewport_frame, TRUE);
    gtk_widget_set_vexpand(shell->viewport_frame, TRUE);

    shell->viewport_overlay = gtk_overlay_new();
    gtk_widget_set_hexpand(shell->viewport_overlay, TRUE);
    gtk_widget_set_vexpand(shell->viewport_overlay, TRUE);

    shell->webview_stack = gtk_stack_new();
    gtk_stack_set_transition_type(GTK_STACK(shell->webview_stack), GTK_STACK_TRANSITION_TYPE_NONE);
    gtk_widget_set_hexpand(shell->webview_stack, TRUE);
    gtk_widget_set_vexpand(shell->webview_stack, TRUE);
    gtk_overlay_set_child(GTK_OVERLAY(shell->viewport_overlay), shell->webview_stack);

    /* Top hairline loading progress bar overlay */
    shell->progress_bar = gtk_progress_bar_new();
    gtk_widget_add_css_class(shell->progress_bar, "cobalt-progress-bar");
    gtk_widget_set_halign(shell->progress_bar, GTK_ALIGN_FILL);
    gtk_widget_set_valign(shell->progress_bar, GTK_ALIGN_START);
    gtk_widget_set_can_target(shell->progress_bar, FALSE);
    gtk_widget_set_visible(shell->progress_bar, FALSE);
    gtk_overlay_add_overlay(GTK_OVERLAY(shell->viewport_overlay), shell->progress_bar);

    /* LEFT-SIDE Frosted-Glass Slide-Over Drawer (GTK_ALIGN_START, right beside sidebar!) */
    shell->drawer_revealer = gtk_revealer_new();
    gtk_revealer_set_transition_type(GTK_REVEALER(shell->drawer_revealer), GTK_REVEALER_TRANSITION_TYPE_SLIDE_RIGHT);
    gtk_revealer_set_transition_duration(GTK_REVEALER(shell->drawer_revealer), 160);
    gtk_revealer_set_reveal_child(GTK_REVEALER(shell->drawer_revealer), FALSE);
    gtk_widget_set_halign(shell->drawer_revealer, GTK_ALIGN_START);
    gtk_widget_set_valign(shell->drawer_revealer, GTK_ALIGN_FILL);
    gtk_widget_set_vexpand(shell->drawer_revealer, TRUE);

    shell->drawer_box = gtk_box_new(GTK_ORIENTATION_VERTICAL, 0);
    gtk_widget_add_css_class(shell->drawer_box, "cobalt-drawer");
    gtk_widget_set_size_request(shell->drawer_box, 320, -1);
    gtk_widget_set_vexpand(shell->drawer_box, TRUE);
    gtk_revealer_set_child(GTK_REVEALER(shell->drawer_revealer), shell->drawer_box);
    gtk_overlay_add_overlay(GTK_OVERLAY(shell->viewport_overlay), shell->drawer_revealer);

    gtk_box_append(GTK_BOX(shell->viewport_frame), shell->viewport_overlay);
    gtk_box_append(GTK_BOX(shell->root_box), shell->viewport_frame);

    /* 1-second timer for live Data Poisoning drawer refresh */
    shell->tick_source_id = g_timeout_add(1000, on_tick_callback, (gpointer)(intptr_t)app_id);
    g_signal_connect(shell->window, "destroy", G_CALLBACK(on_window_destroy), shell);

    gtk_window_present(GTK_WINDOW(shell->window));
}

GdkTexture *cobalt_texture_from_png(const void *data, size_t len) {
    if (!data || len == 0) return NULL;
    GBytes *bytes = g_bytes_new(data, len);
    GError *err = NULL;
    GdkTexture *tex = gdk_texture_new_from_bytes(bytes, &err);
    g_bytes_unref(bytes);
    if (err) {
        g_error_free(err);
    }
    return tex;
}

void cobalt_texture_unref(GdkTexture *tex) {
    if (tex) {
        g_object_unref(tex);
    }
}

void cobalt_shell_apply_chrome_icons(CobaltShell *shell,
                                     GdkTexture *sidebar_tex, GdkTexture *back_tex,
                                     GdkTexture *forward_tex, GdkTexture *reload_tex,
                                     GdkTexture *plus_tex, GdkTexture *poison_tex,
                                     GdkTexture *mods_tex, GdkTexture *speed_tex,
                                     const char *speed_label) {
    if (!shell) return;
    cobalt_button_set_icon(shell->btn_sidebar, sidebar_tex, 16);
    cobalt_button_set_icon(shell->btn_expand_sidebar, sidebar_tex, 16);
    cobalt_button_set_icon(shell->btn_back, back_tex, 15);
    cobalt_button_set_icon(shell->btn_forward, forward_tex, 15);
    cobalt_image_set_texture(shell->img_reload, reload_tex, 15);

    /* + New Tab button */
    GtkWidget *nt_box = gtk_box_new(GTK_ORIENTATION_HORIZONTAL, 7);
    gtk_box_append(GTK_BOX(nt_box), cobalt_image_from_texture(plus_tex, 14));
    GtkWidget *nt_lbl = gtk_label_new("New Tab");
    gtk_label_set_xalign(GTK_LABEL(nt_lbl), 0.0f);
    gtk_box_append(GTK_BOX(nt_box), nt_lbl);
    gtk_button_set_child(GTK_BUTTON(shell->btn_new_tab), nt_box);

    /* Poisoning Shield + subtle cyan active dot */
    GtkWidget *p_box = gtk_box_new(GTK_ORIENTATION_HORIZONTAL, 4);
    gtk_widget_set_valign(p_box, GTK_ALIGN_CENTER);
    gtk_box_append(GTK_BOX(p_box), cobalt_image_from_texture(poison_tex, 16));
    shell->dock_poison_dot = gtk_box_new(GTK_ORIENTATION_HORIZONTAL, 0);
    gtk_widget_add_css_class(shell->dock_poison_dot, "cobalt-cyan-dot");
    gtk_widget_set_size_request(shell->dock_poison_dot, 6, 6);
    gtk_widget_set_valign(shell->dock_poison_dot, GTK_ALIGN_CENTER);
    gtk_box_append(GTK_BOX(p_box), shell->dock_poison_dot);
    gtk_button_set_child(GTK_BUTTON(shell->dock_poison_btn), p_box);

    /* Mods Cube */
    cobalt_button_set_icon(shell->dock_mods_btn, mods_tex, 16);

    /* Speed / Firefox 133 button */
    GtkWidget *s_box = gtk_box_new(GTK_ORIENTATION_HORIZONTAL, 5);
    gtk_widget_set_valign(s_box, GTK_ALIGN_CENTER);
    gtk_box_append(GTK_BOX(s_box), cobalt_image_from_texture(speed_tex, 14));
    shell->dock_speed_label = gtk_label_new(speed_label ? speed_label : "FF 133");
    gtk_box_append(GTK_BOX(s_box), shell->dock_speed_label);
    gtk_button_set_child(GTK_BUTTON(shell->dock_speed_btn), s_box);
}

GtkWidget *cobalt_image_from_texture(GdkTexture *tex, int pixel_size) {
    GtkWidget *img = gtk_image_new();
    if (tex) {
        gtk_image_set_from_paintable(GTK_IMAGE(img), GDK_PAINTABLE(tex));
    }
    if (pixel_size > 0) {
        gtk_image_set_pixel_size(GTK_IMAGE(img), pixel_size);
    }
    return img;
}

void cobalt_image_set_texture(GtkWidget *img, GdkTexture *tex, int pixel_size) {
    if (!img || !GTK_IS_IMAGE(img)) return;
    if (tex) {
        gtk_image_set_from_paintable(GTK_IMAGE(img), GDK_PAINTABLE(tex));
    }
    if (pixel_size > 0) {
        gtk_image_set_pixel_size(GTK_IMAGE(img), pixel_size);
    }
}

void cobalt_button_set_icon(GtkWidget *btn, GdkTexture *tex, int pixel_size) {
    if (!btn || !GTK_IS_BUTTON(btn)) return;
    GtkWidget *img = cobalt_image_from_texture(tex, pixel_size);
    gtk_button_set_child(GTK_BUTTON(btn), img);
}

void cobalt_set_sidebar_visible(CobaltShell *shell, int visible) {
    if (!shell) return;
    gtk_widget_set_visible(shell->sidebar_box, visible ? TRUE : FALSE);
    gtk_widget_set_visible(shell->collapsed_rail, visible ? FALSE : TRUE);
    cobalt_widget_set_class(shell->viewport_frame, "sidebar-hidden", visible ? 0 : 1);
}

void cobalt_set_nav_state(CobaltShell *shell, int can_back, int can_forward, int is_loading,
                          GdkTexture *reload_tex, GdkTexture *stop_tex) {
    if (!shell) return;
    gtk_widget_set_sensitive(shell->btn_back, can_back ? TRUE : FALSE);
    gtk_widget_set_sensitive(shell->btn_forward, can_forward ? TRUE : FALSE);
    if (is_loading) {
        cobalt_image_set_texture(shell->img_reload, stop_tex, 15);
        gtk_widget_set_tooltip_text(shell->btn_reload, "Stop Loading");
    } else {
        cobalt_image_set_texture(shell->img_reload, reload_tex, 15);
        gtk_widget_set_tooltip_text(shell->btn_reload, "Reload (Ctrl+R)");
    }
}

void cobalt_set_progress(CobaltShell *shell, double progress, int visible) {
    if (!shell || !shell->progress_bar) return;
    if (progress < 0.0) progress = 0.0;
    if (progress > 1.0) progress = 1.0;
    gtk_progress_bar_set_fraction(GTK_PROGRESS_BAR(shell->progress_bar), progress);
    gtk_widget_set_visible(shell->progress_bar, visible ? TRUE : FALSE);
}

void cobalt_set_omnibox_text(CobaltShell *shell, const char *text) {
    if (!shell || !shell->omnibox) return;
    gtk_editable_set_text(GTK_EDITABLE(shell->omnibox), text ? text : "");
}

void cobalt_focus_omnibox(CobaltShell *shell) {
    if (!shell || !shell->omnibox) return;
    gtk_widget_grab_focus(shell->omnibox);
    gtk_editable_select_region(GTK_EDITABLE(shell->omnibox), 0, -1);
}

int cobalt_omnibox_has_focus(CobaltShell *shell) {
    if (!shell || !shell->omnibox) return 0;
    return gtk_widget_has_focus(shell->omnibox) ? 1 : 0;
}

void cobalt_set_dock_state(CobaltShell *shell, int poison_enabled, int poison_open,
                           int mods_open, const char *speed_text) {
    if (!shell) return;
    cobalt_widget_set_class(shell->dock_poison_btn, "active", poison_open);
    cobalt_widget_set_class(shell->dock_mods_btn, "active", mods_open);
    if (shell->dock_poison_dot) {
        cobalt_widget_set_class(shell->dock_poison_dot, "paused", poison_enabled ? 0 : 1);
    }
    if (shell->dock_speed_label && speed_text) {
        gtk_label_set_text(GTK_LABEL(shell->dock_speed_label), speed_text);
    }
}

void cobalt_box_clear(GtkWidget *box) {
    if (!box || !GTK_IS_BOX(box)) return;
    GtkWidget *child;
    while ((child = gtk_widget_get_first_child(box)) != NULL) {
        gtk_box_remove(GTK_BOX(box), child);
    }
}

void cobalt_flowbox_clear(GtkWidget *flowbox) {
    if (!flowbox || !GTK_IS_FLOW_BOX(flowbox)) return;
    gtk_flow_box_remove_all(GTK_FLOW_BOX(flowbox));
}

void cobalt_widget_set_class(GtkWidget *w, const char *cls, int active) {
    if (!w || !cls) return;
    if (active) {
        gtk_widget_add_css_class(w, cls);
    } else {
        gtk_widget_remove_css_class(w, cls);
    }
}

void cobalt_label_set_text(GtkWidget *lbl, const char *text) {
    if (!lbl || !GTK_IS_LABEL(lbl)) return;
    gtk_label_set_text(GTK_LABEL(lbl), text ? text : "");
}

void cobalt_widget_set_tooltip(GtkWidget *w, const char *text) {
    if (!w) return;
    gtk_widget_set_tooltip_text(w, text ? text : "");
}

void cobalt_widget_set_visible(GtkWidget *w, int visible) {
    if (!w) return;
    gtk_widget_set_visible(w, visible ? TRUE : FALSE);
}

GtkWidget *cobalt_add_tab_row(int64_t app_id, CobaltShell *shell, int64_t tab_id,
                              const char *title, int is_active, int can_pin,
                              GdkTexture *fallback_tex, GdkTexture *pin_tex, GdkTexture *close_tex,
                              GtkWidget **out_title_label, GtkWidget **out_favicon_img) {
    GtkWidget *row = gtk_box_new(GTK_ORIENTATION_HORIZONTAL, 2);
    gtk_widget_add_css_class(row, "cobalt-tab-row");
    if (is_active) {
        gtk_widget_add_css_class(row, "active");
    }

    GtkWidget *select_btn = gtk_button_new();
    gtk_widget_add_css_class(select_btn, "cobalt-tab-select");
    gtk_widget_set_hexpand(select_btn, TRUE);
    connect_button_action(select_btn, app_id, COBALT_ACT_SELECT_TAB, tab_id, NULL);

    GtkWidget *inner = gtk_box_new(GTK_ORIENTATION_HORIZONTAL, 7);
    GtkWidget *fav_img = cobalt_image_from_texture(fallback_tex, 16);
    GtkWidget *lbl = gtk_label_new(title ? title : "New Tab");
    gtk_widget_add_css_class(lbl, "cobalt-tab-title");
    gtk_label_set_ellipsize(GTK_LABEL(lbl), PANGO_ELLIPSIZE_END);
    gtk_label_set_xalign(GTK_LABEL(lbl), 0.0f);
    gtk_widget_set_hexpand(lbl, TRUE);

    gtk_box_append(GTK_BOX(inner), fav_img);
    gtk_box_append(GTK_BOX(inner), lbl);
    gtk_button_set_child(GTK_BUTTON(select_btn), inner);
    gtk_box_append(GTK_BOX(row), select_btn);

    GtkWidget *actions = gtk_box_new(GTK_ORIENTATION_HORIZONTAL, 3);
    gtk_widget_add_css_class(actions, "cobalt-tab-actions");
    gtk_widget_set_valign(actions, GTK_ALIGN_CENTER);

    if (can_pin) {
        GtkWidget *pin_btn = gtk_button_new();
        gtk_widget_add_css_class(pin_btn, "cobalt-tab-pill");
        gtk_widget_set_tooltip_text(pin_btn, "Pin Tab");
        cobalt_button_set_icon(pin_btn, pin_tex, 12);
        connect_button_action(pin_btn, app_id, COBALT_ACT_PIN_TAB, tab_id, NULL);
        gtk_box_append(GTK_BOX(actions), pin_btn);
    }

    GtkWidget *close_btn = gtk_button_new();
    gtk_widget_add_css_class(close_btn, "cobalt-tab-pill");
    gtk_widget_set_tooltip_text(close_btn, "Close Tab (Ctrl+W)");
    cobalt_button_set_icon(close_btn, close_tex, 12);
    connect_button_action(close_btn, app_id, COBALT_ACT_CLOSE_TAB, tab_id, NULL);
    gtk_box_append(GTK_BOX(actions), close_btn);

    gtk_box_append(GTK_BOX(row), actions);
    gtk_box_append(GTK_BOX(shell->tab_list_box), row);

    if (out_title_label) *out_title_label = lbl;
    if (out_favicon_img) *out_favicon_img = fav_img;
    return row;
}

GtkWidget *cobalt_add_pin_tile(int64_t app_id, CobaltShell *shell, int64_t tab_id,
                               const char *tooltip, int is_active,
                               GdkTexture *fallback_tex, GdkTexture *close_tex,
                               GtkWidget **out_favicon_img) {
    GtkWidget *tile = gtk_overlay_new();
    gtk_widget_add_css_class(tile, "cobalt-pin-tile");
    if (is_active) {
        gtk_widget_add_css_class(tile, "active");
    }
    gtk_widget_set_tooltip_text(tile, tooltip ? tooltip : "");

    GtkWidget *main_btn = gtk_button_new();
    gtk_widget_add_css_class(main_btn, "cobalt-pin-main");
    GtkWidget *fav_img = cobalt_image_from_texture(fallback_tex, 20);
    gtk_button_set_child(GTK_BUTTON(main_btn), fav_img);
    connect_button_action(main_btn, app_id, COBALT_ACT_SELECT_TAB, tab_id, NULL);
    gtk_overlay_set_child(GTK_OVERLAY(tile), main_btn);

    GtkWidget *unpin_btn = gtk_button_new();
    gtk_widget_add_css_class(unpin_btn, "cobalt-pin-unpin");
    gtk_widget_set_tooltip_text(unpin_btn, "Unpin Tab");
    gtk_widget_set_halign(unpin_btn, GTK_ALIGN_END);
    gtk_widget_set_valign(unpin_btn, GTK_ALIGN_START);
    cobalt_button_set_icon(unpin_btn, close_tex, 10);
    connect_button_action(unpin_btn, app_id, COBALT_ACT_UNPIN_TAB, tab_id, NULL);
    gtk_overlay_add_overlay(GTK_OVERLAY(tile), unpin_btn);

    gtk_flow_box_append(GTK_FLOW_BOX(shell->pin_grid), tile);
    if (out_favicon_img) *out_favicon_img = fav_img;
    return tile;
}

/* ---- WebKitWebView signals & helpers ---- */

typedef struct {
    int64_t app_id;
    int64_t tab_id;
} WebViewCBData;

static void wv_cb_free(gpointer data, GClosure *closure) {
    (void)closure;
    g_free(data);
}

static void on_wv_notify_uri(GObject *obj, GParamSpec *pspec, gpointer user_data) {
    (void)pspec;
    WebViewCBData *d = (WebViewCBData *)user_data;
    const char *uri = webkit_web_view_get_uri(WEBKIT_WEB_VIEW(obj));
    cobaltOnWebViewEvent(d->app_id, d->tab_id, COBALT_WV_URI_CHANGED, (char *)(uri ? uri : ""), 0.0);
}

static void on_wv_notify_title(GObject *obj, GParamSpec *pspec, gpointer user_data) {
    (void)pspec;
    WebViewCBData *d = (WebViewCBData *)user_data;
    const char *title = webkit_web_view_get_title(WEBKIT_WEB_VIEW(obj));
    cobaltOnWebViewEvent(d->app_id, d->tab_id, COBALT_WV_TITLE_CHANGED, (char *)(title ? title : ""), 0.0);
}

static void on_wv_notify_loading(GObject *obj, GParamSpec *pspec, gpointer user_data) {
    (void)pspec;
    WebViewCBData *d = (WebViewCBData *)user_data;
    gboolean loading = webkit_web_view_is_loading(WEBKIT_WEB_VIEW(obj));
    cobaltOnWebViewEvent(d->app_id, d->tab_id, COBALT_WV_LOADING_CHANGED, NULL, loading ? 1.0 : 0.0);
}

static void on_wv_notify_progress(GObject *obj, GParamSpec *pspec, gpointer user_data) {
    (void)pspec;
    WebViewCBData *d = (WebViewCBData *)user_data;
    gdouble prog = webkit_web_view_get_estimated_load_progress(WEBKIT_WEB_VIEW(obj));
    cobaltOnWebViewEvent(d->app_id, d->tab_id, COBALT_WV_PROGRESS_CHANGED, NULL, (double)prog);
}

static void on_wv_notify_favicon(GObject *obj, GParamSpec *pspec, gpointer user_data) {
    (void)obj;
    (void)pspec;
    WebViewCBData *d = (WebViewCBData *)user_data;
    cobaltOnWebViewEvent(d->app_id, d->tab_id, COBALT_WV_FAVICON_CHANGED, NULL, 0.0);
}

static void on_wv_load_changed(WebKitWebView *wv, WebKitLoadEvent load_event, gpointer user_data) {
    WebViewCBData *d = (WebViewCBData *)user_data;
    const char *uri = webkit_web_view_get_uri(wv);
    int ev = 0;
    switch (load_event) {
        case WEBKIT_LOAD_STARTED:   ev = COBALT_WV_LOAD_STARTED; break;
        case WEBKIT_LOAD_COMMITTED: ev = COBALT_WV_LOAD_COMMITTED; break;
        case WEBKIT_LOAD_FINISHED:  ev = COBALT_WV_LOAD_FINISHED; break;
        default: return;
    }
    cobaltOnWebViewEvent(d->app_id, d->tab_id, ev, (char *)(uri ? uri : ""), 0.0);
}

static void on_wv_script_message(WebKitUserContentManager *ucm, JSCValue *value, gpointer user_data) {
    (void)ucm;
    WebViewCBData *d = (WebViewCBData *)user_data;
    if (!value) return;
    char *str = jsc_value_to_string(value);
    if (str) {
        cobaltOnWebViewEvent(d->app_id, d->tab_id, COBALT_WV_SCRIPT_MESSAGE, str, 0.0);
        g_free(str);
    }
}

static GtkWidget *on_wv_create(WebKitWebView *wv, WebKitNavigationAction *nav_action, gpointer user_data) {
    (void)wv;
    WebViewCBData *d = (WebViewCBData *)user_data;
    const char *uri = "";
    if (nav_action) {
        WebKitURIRequest *req = webkit_navigation_action_get_request(nav_action);
        if (req) {
            const char *u = webkit_uri_request_get_uri(req);
            if (u) uri = u;
        }
    }
    return cobaltOnWebViewCreate(d->app_id, d->tab_id, (char *)uri);
}

static gboolean on_wv_decide_policy(WebKitWebView *wv, WebKitPolicyDecision *decision,
                                    WebKitPolicyDecisionType decision_type, gpointer user_data) {
    (void)wv;
    WebViewCBData *d = (WebViewCBData *)user_data;
    if (decision_type == WEBKIT_POLICY_DECISION_TYPE_NAVIGATION_ACTION ||
        decision_type == WEBKIT_POLICY_DECISION_TYPE_NEW_WINDOW_ACTION) {
        WebKitNavigationPolicyDecision *nav_dec = WEBKIT_NAVIGATION_POLICY_DECISION(decision);
        WebKitNavigationAction *action = webkit_navigation_policy_decision_get_navigation_action(nav_dec);
        if (action) {
            WebKitURIRequest *req = webkit_navigation_action_get_request(action);
            if (req) {
                const char *target = webkit_uri_request_get_uri(req);
                if (target && !cobaltOnDecideNavigation(d->app_id, d->tab_id, (char *)target)) {
                    webkit_policy_decision_ignore(decision);
                    return TRUE;
                }
            }
        }
    }
    return FALSE;
}

static WebViewCBData *new_wv_cb(int64_t app_id, int64_t tab_id) {
    WebViewCBData *d = g_new0(WebViewCBData, 1);
    d->app_id = app_id;
    d->tab_id = tab_id;
    return d;
}

GtkWidget *cobalt_create_webview(int64_t app_id, CobaltShell *shell, int64_t tab_id,
                                 const char *user_agent, const char *stealth_js,
                                 GtkWidget *related_view) {
    WebKitSettings *settings = webkit_settings_new();
    if (user_agent && user_agent[0] != '\0') {
        webkit_settings_set_user_agent(settings, user_agent);
    }
    webkit_settings_set_enable_mediasource(settings, TRUE);
    webkit_settings_set_enable_webaudio(settings, TRUE);
    webkit_settings_set_enable_webgl(settings, TRUE);
    webkit_settings_set_enable_javascript(settings, TRUE);
    webkit_settings_set_enable_developer_extras(settings, TRUE);
    webkit_settings_set_hardware_acceleration_policy(settings, WEBKIT_HARDWARE_ACCELERATION_POLICY_ALWAYS);
    webkit_settings_set_media_playback_requires_user_gesture(settings, FALSE);

    WebKitUserContentManager *ucm = webkit_user_content_manager_new();
    g_signal_connect_data(ucm, "script-message-received::cobalt",
                          G_CALLBACK(on_wv_script_message), new_wv_cb(app_id, tab_id), wv_cb_free, 0);
    webkit_user_content_manager_register_script_message_handler(ucm, "cobalt", NULL);

    if (stealth_js && stealth_js[0] != '\0') {
        WebKitUserScript *script = webkit_user_script_new(
            stealth_js,
            WEBKIT_USER_CONTENT_INJECT_ALL_FRAMES,
            WEBKIT_USER_SCRIPT_INJECT_AT_DOCUMENT_START,
            NULL,
            NULL
        );
        webkit_user_content_manager_add_script(ucm, script);
        webkit_user_script_unref(script);
    }

    GtkWidget *wv = NULL;
    if (related_view && WEBKIT_IS_WEB_VIEW(related_view)) {
        wv = GTK_WIDGET(g_object_new(
            WEBKIT_TYPE_WEB_VIEW,
            "related-view", WEBKIT_WEB_VIEW(related_view),
            "settings", settings,
            "user-content-manager", ucm,
            NULL
        ));
    } else {
        wv = GTK_WIDGET(g_object_new(
            WEBKIT_TYPE_WEB_VIEW,
            "web-context", shell->web_context,
            "network-session", shell->network_session,
            "settings", settings,
            "user-content-manager", ucm,
            NULL
        ));
    }
    g_object_unref(settings);
    g_object_unref(ucm);

    gtk_widget_set_hexpand(wv, TRUE);
    gtk_widget_set_vexpand(wv, TRUE);

    g_signal_connect_data(wv, "notify::uri", G_CALLBACK(on_wv_notify_uri), new_wv_cb(app_id, tab_id), wv_cb_free, 0);
    g_signal_connect_data(wv, "notify::title", G_CALLBACK(on_wv_notify_title), new_wv_cb(app_id, tab_id), wv_cb_free, 0);
    g_signal_connect_data(wv, "notify::is-loading", G_CALLBACK(on_wv_notify_loading), new_wv_cb(app_id, tab_id), wv_cb_free, 0);
    g_signal_connect_data(wv, "notify::estimated-load-progress", G_CALLBACK(on_wv_notify_progress), new_wv_cb(app_id, tab_id), wv_cb_free, 0);
    g_signal_connect_data(wv, "notify::favicon", G_CALLBACK(on_wv_notify_favicon), new_wv_cb(app_id, tab_id), wv_cb_free, 0);
    g_signal_connect_data(wv, "load-changed", G_CALLBACK(on_wv_load_changed), new_wv_cb(app_id, tab_id), wv_cb_free, 0);
    g_signal_connect_data(wv, "create", G_CALLBACK(on_wv_create), new_wv_cb(app_id, tab_id), wv_cb_free, 0);
    g_signal_connect_data(wv, "decide-policy", G_CALLBACK(on_wv_decide_policy), new_wv_cb(app_id, tab_id), wv_cb_free, 0);

    return wv;
}

void cobalt_stack_add_webview(CobaltShell *shell, GtkWidget *wv, const char *name) {
    if (!shell || !shell->webview_stack || !wv) return;
    gtk_stack_add_named(GTK_STACK(shell->webview_stack), wv, name);
}

void cobalt_stack_show_webview(CobaltShell *shell, const char *name) {
    if (!shell || !shell->webview_stack || !name) return;
    gtk_stack_set_visible_child_name(GTK_STACK(shell->webview_stack), name);
}

void cobalt_stack_remove_webview(CobaltShell *shell, GtkWidget *wv) {
    if (!shell || !shell->webview_stack || !wv) return;
    gtk_stack_remove(GTK_STACK(shell->webview_stack), wv);
}

void cobalt_webview_load_uri(GtkWidget *wv, const char *uri) {
    if (!wv || !uri) return;
    webkit_web_view_load_uri(WEBKIT_WEB_VIEW(wv), uri);
}

void cobalt_webview_set_transparent(GtkWidget *wv, int transparent) {
    if (!wv) return;
    if (transparent) {
        GdkRGBA rgba = { 0.0, 0.0, 0.0, 0.0 };
        webkit_web_view_set_background_color(WEBKIT_WEB_VIEW(wv), &rgba);
    } else {
        GdkRGBA rgba = { 0.08, 0.10, 0.14, 1.0 };
        webkit_web_view_set_background_color(WEBKIT_WEB_VIEW(wv), &rgba);
    }
}

void cobalt_webview_go_back(GtkWidget *wv) {
    if (wv) webkit_web_view_go_back(WEBKIT_WEB_VIEW(wv));
}

void cobalt_webview_go_forward(GtkWidget *wv) {
    if (wv) webkit_web_view_go_forward(WEBKIT_WEB_VIEW(wv));
}

void cobalt_webview_reload(GtkWidget *wv) {
    if (wv) webkit_web_view_reload(WEBKIT_WEB_VIEW(wv));
}

void cobalt_webview_stop(GtkWidget *wv) {
    if (wv) webkit_web_view_stop_loading(WEBKIT_WEB_VIEW(wv));
}

void cobalt_webview_grab_focus(GtkWidget *wv) {
    if (wv) gtk_widget_grab_focus(wv);
}

int cobalt_webview_can_go_back(GtkWidget *wv) {
    return (wv && webkit_web_view_can_go_back(WEBKIT_WEB_VIEW(wv))) ? 1 : 0;
}

int cobalt_webview_can_go_forward(GtkWidget *wv) {
    return (wv && webkit_web_view_can_go_forward(WEBKIT_WEB_VIEW(wv))) ? 1 : 0;
}

int cobalt_webview_is_loading(GtkWidget *wv) {
    return (wv && webkit_web_view_is_loading(WEBKIT_WEB_VIEW(wv))) ? 1 : 0;
}

int cobalt_webview_apply_favicon(GtkWidget *wv, GtkWidget *img, int pixel_size) {
    if (!wv || !img || !GTK_IS_IMAGE(img)) return 0;
    G_GNUC_BEGIN_IGNORE_DEPRECATIONS
    GdkTexture *tex = webkit_web_view_get_favicon(WEBKIT_WEB_VIEW(wv));
    G_GNUC_END_IGNORE_DEPRECATIONS
    if (!tex) return 0;
    gtk_image_set_from_paintable(GTK_IMAGE(img), GDK_PAINTABLE(tex));
    if (pixel_size > 0) {
        gtk_image_set_pixel_size(GTK_IMAGE(img), pixel_size);
    }
    return 1;
}

void cobalt_webview_clear_stylesheets(GtkWidget *wv) {
    if (!wv) return;
    WebKitUserContentManager *ucm = webkit_web_view_get_user_content_manager(WEBKIT_WEB_VIEW(wv));
    if (ucm) {
        webkit_user_content_manager_remove_all_style_sheets(ucm);
    }
}

void cobalt_webview_add_stylesheet(GtkWidget *wv, const char *css) {
    if (!wv || !css || css[0] == '\0') return;
    WebKitUserContentManager *ucm = webkit_web_view_get_user_content_manager(WEBKIT_WEB_VIEW(wv));
    if (!ucm) return;
    WebKitUserStyleSheet *sheet = webkit_user_style_sheet_new(
        css,
        WEBKIT_USER_CONTENT_INJECT_ALL_FRAMES,
        WEBKIT_USER_STYLE_LEVEL_USER,
        NULL,
        NULL
    );
    webkit_user_content_manager_add_style_sheet(ucm, sheet);
    webkit_user_style_sheet_unref(sheet);
}

/* ---- Left-side frosted-glass slide-over drawer builders ---- */

void cobalt_drawer_set_revealed(CobaltShell *shell, int revealed) {
    if (!shell || !shell->drawer_revealer) return;
    gtk_revealer_set_reveal_child(GTK_REVEALER(shell->drawer_revealer), revealed ? TRUE : FALSE);
}

void cobalt_drawer_build_header(int64_t app_id, GtkWidget *drawer_box, const char *title,
                                const char *action_label, int action_code, int action_primary,
                                GdkTexture *close_tex) {
    GtkWidget *hdr = gtk_box_new(GTK_ORIENTATION_HORIZONTAL, 6);
    gtk_widget_set_margin_bottom(hdr, 12);

    GtkWidget *lbl = gtk_label_new(title ? title : "");
    gtk_widget_add_css_class(lbl, "cobalt-drawer-title");
    gtk_label_set_xalign(GTK_LABEL(lbl), 0.0f);
    gtk_widget_set_hexpand(lbl, TRUE);
    gtk_box_append(GTK_BOX(hdr), lbl);

    if (action_label && action_label[0] != '\0' && action_code > 0) {
        GtkWidget *act_btn = gtk_button_new_with_label(action_label);
        gtk_widget_add_css_class(act_btn, "cobalt-drawer-btn");
        if (action_primary) {
            gtk_widget_add_css_class(act_btn, "primary");
        }
        connect_button_action(act_btn, app_id, action_code, 0, NULL);
        gtk_box_append(GTK_BOX(hdr), act_btn);
    }

    GtkWidget *close_btn = gtk_button_new();
    gtk_widget_add_css_class(close_btn, "cobalt-icon-btn");
    gtk_widget_set_tooltip_text(close_btn, "Close (Esc)");
    cobalt_button_set_icon(close_btn, close_tex, 13);
    connect_button_action(close_btn, app_id, COBALT_ACT_CLOSE_DRAWER, 0, NULL);
    gtk_box_append(GTK_BOX(hdr), close_btn);

    gtk_box_append(GTK_BOX(drawer_box), hdr);
}

GtkWidget *cobalt_drawer_add_scroll_box(GtkWidget *drawer_box) {
    GtkWidget *sc = gtk_scrolled_window_new();
    gtk_widget_add_css_class(sc, "cobalt-tabs-scroll");
    gtk_scrolled_window_set_policy(GTK_SCROLLED_WINDOW(sc), GTK_POLICY_NEVER, GTK_POLICY_AUTOMATIC);
    gtk_widget_set_vexpand(sc, TRUE);
    gtk_widget_set_hexpand(sc, TRUE);

    GtkWidget *list_box = gtk_box_new(GTK_ORIENTATION_VERTICAL, 0);
    gtk_scrolled_window_set_child(GTK_SCROLLED_WINDOW(sc), list_box);
    gtk_box_append(GTK_BOX(drawer_box), sc);
    return list_box;
}

void cobalt_drawer_add_mod_row(int64_t app_id, GtkWidget *list_box, const char *mod_id,
                               const char *name, const char *desc, int enabled, int is_core) {
    GtkWidget *card = gtk_box_new(GTK_ORIENTATION_HORIZONTAL, 10);
    gtk_widget_add_css_class(card, "cobalt-drawer-card");

    GtkWidget *text_col = gtk_box_new(GTK_ORIENTATION_VERTICAL, 2);
    gtk_widget_set_hexpand(text_col, TRUE);

    GtkWidget *name_lbl = gtk_label_new(name ? name : mod_id);
    gtk_widget_add_css_class(name_lbl, "cobalt-drawer-name");
    gtk_label_set_xalign(GTK_LABEL(name_lbl), 0.0f);
    gtk_label_set_ellipsize(GTK_LABEL(name_lbl), PANGO_ELLIPSIZE_END);
    gtk_box_append(GTK_BOX(text_col), name_lbl);

    if (desc && desc[0] != '\0') {
        GtkWidget *desc_lbl = gtk_label_new(desc);
        gtk_widget_add_css_class(desc_lbl, "cobalt-drawer-desc");
        gtk_label_set_xalign(GTK_LABEL(desc_lbl), 0.0f);
        gtk_label_set_wrap(GTK_LABEL(desc_lbl), TRUE);
        gtk_label_set_lines(GTK_LABEL(desc_lbl), 2);
        gtk_label_set_ellipsize(GTK_LABEL(desc_lbl), PANGO_ELLIPSIZE_END);
        gtk_box_append(GTK_BOX(text_col), desc_lbl);
    }

    gtk_box_append(GTK_BOX(card), text_col);

    if (is_core) {
        GtkWidget *pill = gtk_label_new("CORE");
        gtk_widget_add_css_class(pill, "cobalt-core-pill");
        gtk_widget_set_valign(pill, GTK_ALIGN_CENTER);
        gtk_box_append(GTK_BOX(card), pill);
    } else {
        GtkWidget *sw = gtk_switch_new();
        gtk_widget_add_css_class(sw, "cobalt-switch");
        gtk_widget_set_valign(sw, GTK_ALIGN_CENTER);
        gtk_switch_set_active(GTK_SWITCH(sw), enabled ? TRUE : FALSE);
        ActionData *ad = g_new0(ActionData, 1);
        ad->app_id = app_id;
        ad->action = COBALT_ACT_TOGGLE_MOD;
        ad->arg2 = g_strdup(mod_id ? mod_id : "");
        g_signal_connect_data(sw, "state-set", G_CALLBACK(on_switch_state_set), ad, action_data_free, 0);
        gtk_box_append(GTK_BOX(card), sw);
    }

    gtk_box_append(GTK_BOX(list_box), card);
}

void cobalt_drawer_add_poison_controls(int64_t app_id, GtkWidget *drawer_box, int enabled) {
    GtkWidget *col = gtk_box_new(GTK_ORIENTATION_VERTICAL, 8);
    gtk_widget_set_margin_bottom(col, 10);

    GtkWidget *row = gtk_box_new(GTK_ORIENTATION_HORIZONTAL, 10);
    GtkWidget *lbl = gtk_label_new(enabled ? "Active Defense" : "Paused");
    gtk_widget_add_css_class(lbl, "cobalt-drawer-name");
    gtk_label_set_xalign(GTK_LABEL(lbl), 0.0f);
    gtk_widget_set_hexpand(lbl, TRUE);
    gtk_box_append(GTK_BOX(row), lbl);

    GtkWidget *sw = gtk_switch_new();
    gtk_widget_add_css_class(sw, "cobalt-switch");
    gtk_widget_set_valign(sw, GTK_ALIGN_CENTER);
    gtk_switch_set_active(GTK_SWITCH(sw), enabled ? TRUE : FALSE);
    ActionData *ad = g_new0(ActionData, 1);
    ad->app_id = app_id;
    ad->action = COBALT_ACT_SET_POISONING;
    g_signal_connect_data(sw, "state-set", G_CALLBACK(on_switch_state_set), ad, action_data_free, 0);
    gtk_box_append(GTK_BOX(row), sw);

    GtkWidget *burst_btn = gtk_button_new_with_label("Trigger Decoy Burst");
    gtk_widget_add_css_class(burst_btn, "cobalt-drawer-btn");
    gtk_widget_add_css_class(burst_btn, "primary");
    gtk_widget_set_hexpand(burst_btn, TRUE);
    connect_button_action(burst_btn, app_id, COBALT_ACT_DECOY_BURST, 0, NULL);

    gtk_box_append(GTK_BOX(col), row);
    gtk_box_append(GTK_BOX(col), burst_btn);
    gtk_box_append(GTK_BOX(drawer_box), col);
}

static GtkWidget *make_metric_box(const char *label, uint64_t val) {
    GtkWidget *box = gtk_box_new(GTK_ORIENTATION_VERTICAL, 2);
    gtk_widget_add_css_class(box, "cobalt-metric-box");
    gtk_widget_set_hexpand(box, TRUE);

    char numbuf[32];
    snprintf(numbuf, sizeof(numbuf), "%llu", (unsigned long long)val);
    GtkWidget *v = gtk_label_new(numbuf);
    gtk_widget_add_css_class(v, "cobalt-metric-val");
    gtk_label_set_xalign(GTK_LABEL(v), 0.0f);

    GtkWidget *l = gtk_label_new(label);
    gtk_widget_add_css_class(l, "cobalt-metric-lbl");
    gtk_label_set_xalign(GTK_LABEL(l), 0.0f);

    gtk_box_append(GTK_BOX(box), v);
    gtk_box_append(GTK_BOX(box), l);
    return box;
}

void cobalt_drawer_add_poison_metrics(GtkWidget *drawer_box, uint64_t total, uint64_t decoys,
                                      uint64_t params, uint64_t cookies, uint64_t blocked) {
    GtkWidget *grid = gtk_box_new(GTK_ORIENTATION_VERTICAL, 6);
    gtk_widget_set_margin_bottom(grid, 10);

    GtkWidget *r1 = gtk_box_new(GTK_ORIENTATION_HORIZONTAL, 6);
    gtk_box_set_homogeneous(GTK_BOX(r1), TRUE);
    gtk_box_append(GTK_BOX(r1), make_metric_box("Total Events", total));
    gtk_box_append(GTK_BOX(r1), make_metric_box("Decoys Sent", decoys));

    GtkWidget *r2 = gtk_box_new(GTK_ORIENTATION_HORIZONTAL, 6);
    gtk_box_set_homogeneous(GTK_BOX(r2), TRUE);
    gtk_box_append(GTK_BOX(r2), make_metric_box("Params", params));
    gtk_box_append(GTK_BOX(r2), make_metric_box("Cookies", cookies));
    gtk_box_append(GTK_BOX(r2), make_metric_box("Blocked", blocked));

    gtk_box_append(GTK_BOX(grid), r1);
    gtk_box_append(GTK_BOX(grid), r2);
    gtk_box_append(GTK_BOX(drawer_box), grid);
}

void cobalt_drawer_add_poison_event(GtkWidget *list_box, const char *timestamp, const char *kind,
                                    const char *target, const char *detail) {
    GtkWidget *item = gtk_box_new(GTK_ORIENTATION_VERTICAL, 2);
    gtk_widget_add_css_class(item, "cobalt-event-item");

    GtkWidget *top = gtk_box_new(GTK_ORIENTATION_HORIZONTAL, 6);
    GtkWidget *ts_lbl = gtk_label_new(timestamp ? timestamp : "");
    gtk_widget_add_css_class(ts_lbl, "cobalt-event-meta");
    GtkWidget *kind_lbl = gtk_label_new(kind ? kind : "");
    gtk_widget_add_css_class(kind_lbl, "cobalt-event-kind");
    gtk_box_append(GTK_BOX(top), ts_lbl);
    gtk_box_append(GTK_BOX(top), kind_lbl);
    gtk_box_append(GTK_BOX(item), top);

    if (target && target[0] != '\0') {
        GtkWidget *t_lbl = gtk_label_new(target);
        gtk_widget_add_css_class(t_lbl, "cobalt-event-target");
        gtk_label_set_xalign(GTK_LABEL(t_lbl), 0.0f);
        gtk_label_set_ellipsize(GTK_LABEL(t_lbl), PANGO_ELLIPSIZE_END);
        gtk_box_append(GTK_BOX(item), t_lbl);
    }
    if (detail && detail[0] != '\0') {
        GtkWidget *d_lbl = gtk_label_new(detail);
        gtk_widget_add_css_class(d_lbl, "cobalt-event-meta");
        gtk_label_set_xalign(GTK_LABEL(d_lbl), 0.0f);
        gtk_label_set_ellipsize(GTK_LABEL(d_lbl), PANGO_ELLIPSIZE_END);
        gtk_box_append(GTK_BOX(item), d_lbl);
    }

    gtk_box_append(GTK_BOX(list_box), item);
}

void cobalt_drawer_add_empty_label(GtkWidget *list_box, const char *text) {
    GtkWidget *lbl = gtk_label_new(text ? text : "");
    gtk_widget_add_css_class(lbl, "cobalt-drawer-desc");
    gtk_label_set_xalign(GTK_LABEL(lbl), 0.0f);
    gtk_widget_set_margin_top(lbl, 8);
    gtk_box_append(GTK_BOX(list_box), lbl);
}

void cobalt_drawer_add_footer_link(int64_t app_id, GtkWidget *drawer_box, const char *label, int action_code) {
    GtkWidget *btn = gtk_button_new_with_label(label ? label : "");
    gtk_widget_add_css_class(btn, "cobalt-drawer-footer");
    gtk_widget_set_halign(btn, GTK_ALIGN_START);
    connect_button_action(btn, app_id, action_code, 0, NULL);
    gtk_box_append(GTK_BOX(drawer_box), btn);
}
