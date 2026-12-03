#ifndef COBALT_WEBKIT_BRIDGE_H
#define COBALT_WEBKIT_BRIDGE_H

#include <stdint.h>
#include <gtk/gtk.h>
#include <gdk/gdkkeysyms.h>
#include <webkit/webkit.h>

enum {
    COBALT_ACT_TOGGLE_SIDEBAR = 1,
    COBALT_ACT_BACK,
    COBALT_ACT_FORWARD,
    COBALT_ACT_RELOAD_OR_STOP,
    COBALT_ACT_NEW_TAB,
    COBALT_ACT_SELECT_TAB,
    COBALT_ACT_PIN_TAB,
    COBALT_ACT_UNPIN_TAB,
    COBALT_ACT_CLOSE_TAB,
    COBALT_ACT_OMNIBOX_ACTIVATE,
    COBALT_ACT_OMNIBOX_FOCUS_IN,
    COBALT_ACT_OMNIBOX_FOCUS_OUT,
    COBALT_ACT_TOGGLE_POISON_DRAWER,
    COBALT_ACT_TOGGLE_MODS_DRAWER,
    COBALT_ACT_CLOSE_DRAWER,
    COBALT_ACT_OPEN_ABOUT,
    COBALT_ACT_OPEN_MODS_PAGE,
    COBALT_ACT_OPEN_POISON_PAGE,
    COBALT_ACT_RELOAD_MODS,
    COBALT_ACT_TOGGLE_MOD,
    COBALT_ACT_SET_POISONING,
    COBALT_ACT_DECOY_BURST,
};

enum {
    COBALT_WV_URI_CHANGED = 1,
    COBALT_WV_TITLE_CHANGED,
    COBALT_WV_LOADING_CHANGED,
    COBALT_WV_PROGRESS_CHANGED,
    COBALT_WV_FAVICON_CHANGED,
    COBALT_WV_LOAD_STARTED,
    COBALT_WV_LOAD_COMMITTED,
    COBALT_WV_LOAD_FINISHED,
    COBALT_WV_SCRIPT_MESSAGE,
};

enum {
    COBALT_IDLE_QUIT = 1,
    COBALT_IDLE_REFRESH_POISON,
};

typedef struct {
    GtkApplication      *gtk_app;
    GtkWidget           *window;
    GtkWidget           *root_box;
    GtkWidget           *collapsed_rail;
    GtkWidget           *sidebar_box;
    GtkWidget           *btn_sidebar;
    GtkWidget           *btn_expand_sidebar;
    GtkWidget           *btn_back;
    GtkWidget           *btn_forward;
    GtkWidget           *btn_reload;
    GtkWidget           *img_reload;
    GtkWidget           *omnibox;
    GtkWidget           *pin_grid;
    GtkWidget           *pin_divider;
    GtkWidget           *tab_list_box;
    GtkWidget           *btn_new_tab;
    GtkWidget           *dock_poison_btn;
    GtkWidget           *dock_poison_dot;
    GtkWidget           *dock_mods_btn;
    GtkWidget           *dock_speed_btn;
    GtkWidget           *dock_speed_label;

    GtkWidget           *viewport_frame;
    GtkWidget           *viewport_overlay;
    GtkWidget           *webview_stack;
    GtkWidget           *progress_bar;
    GtkWidget           *drawer_revealer;
    GtkWidget           *drawer_box;

    WebKitWebContext     *web_context;
    WebKitNetworkSession *network_session;
    guint                 tick_source_id;
} CobaltShell;

/* Application lifecycle */
int cobalt_run_gtk_app(int64_t app_id, CobaltShell *shell);
void cobalt_shell_build(int64_t app_id, CobaltShell *shell, const char *css,
                        const char *proxy_url, int width, int height);
void cobalt_shell_destroy(CobaltShell *shell);
void cobalt_schedule_idle(int64_t app_id, int op);
void cobalt_quit_app(CobaltShell *shell);

/* Icon & texture helpers */
GdkTexture *cobalt_texture_from_png(const void *data, size_t len);
void cobalt_texture_unref(GdkTexture *tex);
GtkWidget *cobalt_image_from_texture(GdkTexture *tex, int pixel_size);
void cobalt_image_set_texture(GtkWidget *img, GdkTexture *tex, int pixel_size);
void cobalt_button_set_icon(GtkWidget *btn, GdkTexture *tex, int pixel_size);
void cobalt_shell_apply_chrome_icons(CobaltShell *shell,
                                     GdkTexture *sidebar_tex, GdkTexture *back_tex,
                                     GdkTexture *forward_tex, GdkTexture *reload_tex,
                                     GdkTexture *plus_tex, GdkTexture *poison_tex,
                                     GdkTexture *mods_tex, GdkTexture *speed_tex,
                                     const char *speed_label);

/* Shell widget updates */
void cobalt_set_sidebar_visible(CobaltShell *shell, int visible);
void cobalt_set_nav_state(CobaltShell *shell, int can_back, int can_forward, int is_loading,
                          GdkTexture *reload_tex, GdkTexture *stop_tex);
void cobalt_set_progress(CobaltShell *shell, double progress, int visible);
void cobalt_set_omnibox_text(CobaltShell *shell, const char *text);
void cobalt_focus_omnibox(CobaltShell *shell);
int cobalt_omnibox_has_focus(CobaltShell *shell);
void cobalt_set_dock_state(CobaltShell *shell, int poison_enabled, int poison_open,
                           int mods_open, const char *speed_text);

/* Tab list & pinned tile construction */
void cobalt_box_clear(GtkWidget *box);
void cobalt_flowbox_clear(GtkWidget *flowbox);

GtkWidget *cobalt_add_tab_row(int64_t app_id, CobaltShell *shell, int64_t tab_id,
                              const char *title, int is_active, int can_pin,
                              GdkTexture *fallback_tex, GdkTexture *pin_tex, GdkTexture *close_tex,
                              GtkWidget **out_title_label, GtkWidget **out_favicon_img);

GtkWidget *cobalt_add_pin_tile(int64_t app_id, CobaltShell *shell, int64_t tab_id,
                               const char *tooltip, int is_active,
                               GdkTexture *fallback_tex, GdkTexture *close_tex,
                               GtkWidget **out_favicon_img);

void cobalt_widget_set_class(GtkWidget *w, const char *cls, int active);
void cobalt_label_set_text(GtkWidget *lbl, const char *text);
void cobalt_widget_set_tooltip(GtkWidget *w, const char *text);
void cobalt_widget_set_visible(GtkWidget *w, int visible);

/* WebView lifecycle & operations */
GtkWidget *cobalt_create_webview(int64_t app_id, CobaltShell *shell, int64_t tab_id,
                                 const char *user_agent, const char *stealth_js,
                                 GtkWidget *related_view);
void cobalt_stack_add_webview(CobaltShell *shell, GtkWidget *wv, const char *name);
void cobalt_stack_show_webview(CobaltShell *shell, const char *name);
void cobalt_stack_remove_webview(CobaltShell *shell, GtkWidget *wv);
void cobalt_webview_load_uri(GtkWidget *wv, const char *uri);
void cobalt_webview_set_transparent(GtkWidget *wv, int transparent);
void cobalt_webview_go_back(GtkWidget *wv);
void cobalt_webview_go_forward(GtkWidget *wv);
void cobalt_webview_reload(GtkWidget *wv);
void cobalt_webview_stop(GtkWidget *wv);
void cobalt_webview_grab_focus(GtkWidget *wv);
int cobalt_webview_can_go_back(GtkWidget *wv);
int cobalt_webview_can_go_forward(GtkWidget *wv);
int cobalt_webview_is_loading(GtkWidget *wv);
int cobalt_webview_apply_favicon(GtkWidget *wv, GtkWidget *img, int pixel_size);
void cobalt_webview_clear_stylesheets(GtkWidget *wv);
void cobalt_webview_add_stylesheet(GtkWidget *wv, const char *css);

/* Left-side slide-over drawer builders */
void cobalt_drawer_set_revealed(CobaltShell *shell, int revealed);
void cobalt_drawer_build_header(int64_t app_id, GtkWidget *drawer_box, const char *title,
                                const char *action_label, int action_code, int action_primary,
                                GdkTexture *close_tex);
GtkWidget *cobalt_drawer_add_scroll_box(GtkWidget *drawer_box);
void cobalt_drawer_add_mod_row(int64_t app_id, GtkWidget *list_box, const char *mod_id,
                               const char *name, const char *desc, int enabled, int is_core);
void cobalt_drawer_add_poison_controls(int64_t app_id, GtkWidget *drawer_box, int enabled);
void cobalt_drawer_add_poison_metrics(GtkWidget *drawer_box, uint64_t total, uint64_t decoys,
                                      uint64_t params, uint64_t cookies, uint64_t blocked);
void cobalt_drawer_add_poison_event(GtkWidget *list_box, const char *timestamp, const char *kind,
                                    const char *target, const char *detail);
void cobalt_drawer_add_empty_label(GtkWidget *list_box, const char *text);
void cobalt_drawer_add_footer_link(int64_t app_id, GtkWidget *drawer_box, const char *label, int action_code);

#endif /* COBALT_WEBKIT_BRIDGE_H */
