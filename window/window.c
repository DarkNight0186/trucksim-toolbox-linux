// The window of TruckSim Toolbox: it shows the program's own page and nothing else.
//
// The program starts it with the page's address. "show" on stdin brings it to the front; it prints "ready" once the page is there.
#include <gio/gunixinputstream.h>
#include <gtk/gtk.h>
#include <stdio.h>
#include <string.h>
#include <webkit/webkit.h>

#define ID "trucksim-toolbox-linux"

static GtkWindow *window;
static const char *address;
static GMainLoop *loop;
static int result = 0;

static void read_line(GObject *source, GAsyncResult *answer, gpointer unused) {
  char *line = g_data_input_stream_read_line_finish_utf8(G_DATA_INPUT_STREAM(source), answer, NULL, NULL);
  if (line == NULL) { // the program is gone
    g_main_loop_quit(loop);
    return;
  }
  if (g_str_has_prefix(line, "show")) {
    if (line[4] == ' ' && line[5] != 0) gtk_window_set_startup_id(window, line + 5);
    gtk_window_present(window);
  }
  g_free(line);
  g_data_input_stream_read_line_async(G_DATA_INPUT_STREAM(source), G_PRIORITY_DEFAULT, NULL, read_line, NULL);
}

static gboolean own_page(const char *uri) { return uri != NULL && g_str_has_prefix(uri, address); }

static gboolean decide(WebKitWebView *view, WebKitPolicyDecision *decision, WebKitPolicyDecisionType type, gpointer unused) {
  if (type == WEBKIT_POLICY_DECISION_TYPE_RESPONSE) return FALSE;
  WebKitNavigationAction *action = webkit_navigation_policy_decision_get_navigation_action(WEBKIT_NAVIGATION_POLICY_DECISION(decision));
  const char *uri = webkit_uri_request_get_uri(webkit_navigation_action_get_request(action));
  if (type == WEBKIT_POLICY_DECISION_TYPE_NAVIGATION_ACTION && own_page(uri)) return FALSE;
  if (uri != NULL && g_str_has_prefix(uri, "https://")) {
    GtkUriLauncher *launcher = gtk_uri_launcher_new(uri);
    gtk_uri_launcher_launch(launcher, window, NULL, NULL, NULL);
    g_object_unref(launcher);
  }
  webkit_policy_decision_ignore(decision);
  return TRUE;
}

static void loaded(WebKitWebView *view, WebKitLoadEvent event, gpointer unused) {
  if (event != WEBKIT_LOAD_FINISHED) return;
  puts("ready");
  fflush(stdout);
}

static void died(WebKitWebView *view, WebKitWebProcessTerminationReason reason, gpointer unused) {
  fprintf(stderr, "the page's process ended (%d)\n", reason);
  result = 1;
  g_main_loop_quit(loop);
}

static gboolean closed(GtkWindow *w, gpointer unused) {
  g_main_loop_quit(loop);
  return FALSE;
}

int main(int argc, char **argv) {
  if (argc < 2) return 2;
  address = argv[1];
  g_set_prgname(ID);
  g_set_application_name("TruckSim Toolbox");
  // Some NVIDIA drivers show an empty window with the faster path; this page does not need it.
  g_setenv("WEBKIT_DISABLE_DMABUF_RENDERER", "1", FALSE);
  if (!gtk_init_check()) {
    fprintf(stderr, "no display\n");
    return 1;
  }
  loop = g_main_loop_new(NULL, FALSE);
  window = GTK_WINDOW(gtk_window_new());
  gtk_window_set_title(window, "TruckSim Toolbox");
  gtk_window_set_icon_name(window, ID);
  gtk_window_set_default_size(window, 1120, 780);
  WebKitNetworkSession *session = webkit_network_session_new_ephemeral();
  WebKitWebView *view = g_object_new(WEBKIT_TYPE_WEB_VIEW, "network-session", session, NULL);
  WebKitSettings *settings = webkit_web_view_get_settings(view);
  webkit_settings_set_javascript_can_access_clipboard(settings, TRUE);
  GdkRGBA back;
  gboolean dark = FALSE;
  g_object_get(gtk_settings_get_default(), "gtk-application-prefer-dark-theme", &dark, NULL);
  gdk_rgba_parse(&back, dark ? "#14181d" : "#eef1f3");
  webkit_web_view_set_background_color(view, &back);
  g_signal_connect(view, "decide-policy", G_CALLBACK(decide), NULL);
  g_signal_connect(view, "load-changed", G_CALLBACK(loaded), NULL);
  g_signal_connect(view, "web-process-terminated", G_CALLBACK(died), NULL);
  g_signal_connect(window, "close-request", G_CALLBACK(closed), NULL);
  gtk_window_set_child(window, GTK_WIDGET(view));
  webkit_web_view_load_uri(view, address);
  gtk_window_present(window);
  GInputStream *in = g_unix_input_stream_new(0, FALSE);
  g_data_input_stream_read_line_async(g_data_input_stream_new(in), G_PRIORITY_DEFAULT, NULL, read_line, NULL);
  g_main_loop_run(loop);
  return result;
}
