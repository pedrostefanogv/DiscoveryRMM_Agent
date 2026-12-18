#define WIN32_LEAN_AND_MEAN
#include <windows.h>
#include <stdint.h>
#include <stdio.h>
#include <stdlib.h>
#include <string.h>

// Minimal OpenH264 2.x ABI (loaded dynamically via LoadLibraryW — zero static linking).
typedef enum {
    DISC_OH264_CAMERA_VIDEO_REAL_TIME = 0,
    DISC_OH264_SCREEN_CONTENT_REAL_TIME = 1
} DiscOH264UsageType;

typedef enum {
    DISC_OH264_RC_QUALITY_MODE = 0,
    DISC_OH264_RC_BITRATE_MODE = 1,
    DISC_OH264_RC_BUFFERBASED_MODE = 2,
    DISC_OH264_RC_TIMESTAMP_MODE = 3,
    DISC_OH264_RC_BITRATE_MODE_POST_SKIP = 4,
    DISC_OH264_RC_OFF_MODE = -1
} DiscOH264RCMode;

typedef enum {
    DISC_OH264_CSP_I420 = 23
} DiscOH264ColorSpace;

typedef enum {
    DISC_OH264_FRAME_IDR = 1,
    DISC_OH264_FRAME_I   = 2,
    DISC_OH264_FRAME_P   = 3,
    DISC_OH264_FRAME_SKIP = 4
} DiscOH264FrameType;

typedef struct {
    int iUsageType;
    int iPicWidth;
    int iPicHeight;
    int iTargetBitrate;
    int iRCMode;
    float fMaxFrameRate;
} DiscSEncParamBase;

typedef struct {
    int iColorFormat;
    int iStride[4];
    unsigned char* pData[4];
    int iPicWidth;
    int iPicHeight;
    long long uiTimeStamp;
} DiscSSourcePicture;

typedef struct {
    unsigned char uiTemporalId;
    unsigned char uiSpatialId;
    unsigned char uiQualityId;
    int           eFrameType;
    unsigned char uiLayerType;
    int           iSubSeqId;
    int           iNalCount;
    int*          pNalLengthInByte;
    unsigned char* pBsBuf;
} DiscSLayerBSInfo;

typedef struct {
    int iLayerNum;
    DiscSLayerBSInfo sLayerInfo[128];
    int eFrameType;
    int iFrameSizeInBytes;
    long long uiTimeStamp;
} DiscSFrameBSInfo;

// ISVCEncoder C++ vtable layout (OpenH264 2.x).
// Note: ISVCEncoder has no virtual destructor at slot 0; Initialize is slot 0.
typedef struct DiscISVCEncoder DiscISVCEncoder;
typedef struct {
    int (__stdcall *Initialize)(DiscISVCEncoder* This, const DiscSEncParamBase* pParam);
    int (__stdcall *InitializeExt)(DiscISVCEncoder* This, const void* pParam);
    int (__stdcall *GetDefaultParams)(DiscISVCEncoder* This, void* pParam);
    int (__stdcall *Uninitialize)(DiscISVCEncoder* This);
    int (__stdcall *EncodeFrame)(DiscISVCEncoder* This, const DiscSSourcePicture* kpSrcPic, DiscSFrameBSInfo* pBsInfo);
    int (__stdcall *EncodeParameterSets)(DiscISVCEncoder* This, DiscSFrameBSInfo* pBsInfo);
    // OpenH264 2.x: int ForceIntraFrame(bool bIDR, int iLayerId = -1).
    // sizeof(bool) == 1 no MSVC, entao unsigned char + int preserva o ABI;
    // omitir iLayerId faz o encoder ler lixo de registrador (ForceCodingIDR vira no-op).
    int (__stdcall *ForceIntraFrame)(DiscISVCEncoder* This, unsigned char bIDR, int iLayerId);
    int (__stdcall *SetOption)(DiscISVCEncoder* This, int eOptionId, void* pOption);
    int (__stdcall *GetOption)(DiscISVCEncoder* This, int eOptionId, void* pOption);
} DiscISVCEncoderVtbl;

struct DiscISVCEncoder {
    const DiscISVCEncoderVtbl* lpVtbl;
};

typedef int (*PFN_WelsCreateSVCEncoder)(DiscISVCEncoder** ppEncoder);
typedef void (*PFN_WelsDestroySVCEncoder)(DiscISVCEncoder* pEncoder);

#define DISC_ENCODER_OPTION_BITRATE 5
#define DISC_ENCODER_OPTION_MAX_BITRATE 6
// Valores de ENCODER_OPTION em codec_app_def.h (OpenH264 2.4.1):
//   ENCODER_OPTION_IDR_INTERVAL = 1  (int*, periodo de IDR em frames)
//   ENCODER_OPTION_RC_FRAME_SKIP = 9 (bool*, permite o RC pular frames)
#define DISC_ENCODER_OPTION_IDR_INTERVAL 1
#define DISC_ENCODER_OPTION_RC_FRAME_SKIP 9

typedef struct {
    HMODULE dll;
    DiscISVCEncoder* enc;
    PFN_WelsDestroySVCEncoder destroy_fn;
    int width;
    int height;
    int fps;
    int bitrate_kbps;
    uint8_t* i420;
    uint8_t* out_buf;
    int out_cap;
} DiscOpenH264;

static void bgra_to_i420(const uint8_t* bgra, int stride, int w, int h, uint8_t* dst) {
    uint8_t* y_plane = dst;
    uint8_t* u_plane = dst + (w * h);
    uint8_t* v_plane = u_plane + ((w / 2) * (h / 2));

    for (int j = 0; j < h; j++) {
        const uint8_t* row = bgra + j * stride;
        uint8_t* y_row = y_plane + j * w;
        for (int i = 0; i < w; i++) {
            int b = row[i * 4 + 0];
            int g = row[i * 4 + 1];
            int r = row[i * 4 + 2];
            int y = ((66 * r + 129 * g + 25 * b + 128) >> 8) + 16;
            if (y < 0) y = 0; else if (y > 255) y = 255;
            y_row[i] = (uint8_t)y;

            if ((j & 1) == 0 && (i & 1) == 0) {
                int u = ((-38 * r - 74 * g + 112 * b + 128) >> 8) + 128;
                int v = ((112 * r - 94 * g - 18 * b + 128) >> 8) + 128;
                if (u < 0) u = 0; else if (u > 255) u = 255;
                if (v < 0) v = 0; else if (v > 255) v = 255;
                int uv_idx = (j / 2) * (w / 2) + (i / 2);
                u_plane[uv_idx] = (uint8_t)u;
                v_plane[uv_idx] = (uint8_t)v;
            }
        }
    }
}

static DiscOpenH264* oh264_create(const wchar_t* dll_path, int w, int h, int fps, int bitrate_kbps) {
    HMODULE dll = LoadLibraryW(dll_path);
    if (!dll) return NULL;

    PFN_WelsCreateSVCEncoder create_fn = (PFN_WelsCreateSVCEncoder)GetProcAddress(dll, "WelsCreateSVCEncoder");
    PFN_WelsDestroySVCEncoder destroy_fn = (PFN_WelsDestroySVCEncoder)GetProcAddress(dll, "WelsDestroySVCEncoder");
    if (!create_fn || !destroy_fn) {
        FreeLibrary(dll);
        return NULL;
    }

    DiscISVCEncoder* enc = NULL;
    if (create_fn(&enc) != 0 || !enc) {
        FreeLibrary(dll);
        return NULL;
    }

    DiscSEncParamBase param;
    memset(&param, 0, sizeof(param));
    param.iUsageType = DISC_OH264_SCREEN_CONTENT_REAL_TIME;
    param.iPicWidth = w;
    param.iPicHeight = h;
    param.iTargetBitrate = bitrate_kbps * 1000;
    param.iRCMode = DISC_OH264_RC_BITRATE_MODE;
    param.fMaxFrameRate = (float)(fps > 0 ? fps : 30);

    if (enc->lpVtbl->Initialize(enc, &param) != 0) {
        destroy_fn(enc);
        FreeLibrary(dll);
        return NULL;
    }

    // DESEMPENHO (2026-12-18): com Initialize(SEncParamBase) o OpenH264 2.4.1
    // acabava gerando IDR em TODO frame (all-intra: a sonda mostrou SPS+PPS+IDR
    // em f=0..5). Em tela 1400x990 isso dava encode de ~100-140 ms e o rate
    // control entrava em iContinualSkipFrames (fps real ~1,6). Definimos
    // explicitamente o período de IDR (~2 s) — os frames inter passam a ser P —
    // e desligamos o skip de frames do RC.
    {
        int idr_interval = (fps > 0 ? fps : 30) * 2;
        if (enc->lpVtbl->SetOption(enc, DISC_ENCODER_OPTION_IDR_INTERVAL, &idr_interval) != 0) {
            fprintf(stderr, "[openh264] SetOption(IDR_INTERVAL=%d) falhou; IDR periodico pode nao ser aplicado\n", idr_interval);
        }
        unsigned char frame_skip = 0;
        if (enc->lpVtbl->SetOption(enc, DISC_ENCODER_OPTION_RC_FRAME_SKIP, &frame_skip) != 0) {
            fprintf(stderr, "[openh264] SetOption(RC_FRAME_SKIP=0) falhou; RC pode pular frames\n");
        }
    }

    DiscOpenH264* ctx = (DiscOpenH264*)calloc(1, sizeof(DiscOpenH264));
    ctx->dll = dll;
    ctx->enc = enc;
    ctx->destroy_fn = destroy_fn;
    ctx->width = w;
    ctx->height = h;
    ctx->fps = fps > 0 ? fps : 30;
    ctx->bitrate_kbps = bitrate_kbps > 0 ? bitrate_kbps : 4000;
    ctx->i420 = (uint8_t*)malloc((size_t)(w * h * 3 / 2));
    return ctx;
}

static int oh264_encode_bgra(
    DiscOpenH264* ctx,
    const uint8_t* bgra,
    int stride,
    int64_t pts_ms,
    int force_idr,
    uint8_t** out_data,
    int* out_len,
    int* out_is_keyframe
) {
    if (!ctx || !ctx->enc || !bgra) return -1;
    if (force_idr) {
        // -1 = todos os layers (default da assinatura real do OpenH264 2.x).
        ctx->enc->lpVtbl->ForceIntraFrame(ctx->enc, 1, -1);
    }
    bgra_to_i420(bgra, stride, ctx->width, ctx->height, ctx->i420);

    DiscSSourcePicture pic;
    memset(&pic, 0, sizeof(pic));
    pic.iColorFormat = DISC_OH264_CSP_I420;
    pic.iPicWidth = ctx->width;
    pic.iPicHeight = ctx->height;
    pic.iStride[0] = ctx->width;
    pic.iStride[1] = ctx->width / 2;
    pic.iStride[2] = ctx->width / 2;
    pic.pData[0] = ctx->i420;
    pic.pData[1] = ctx->i420 + (ctx->width * ctx->height);
    pic.pData[2] = pic.pData[1] + ((ctx->width / 2) * (ctx->height / 2));
    pic.uiTimeStamp = pts_ms;

    DiscSFrameBSInfo info;
    memset(&info, 0, sizeof(info));
    if (ctx->enc->lpVtbl->EncodeFrame(ctx->enc, &pic, &info) != 0) {
        return -2;
    }
    if (info.eFrameType == DISC_OH264_FRAME_SKIP || info.iFrameSizeInBytes <= 0) {
        *out_data = NULL;
        *out_len = 0;
        *out_is_keyframe = 0;
        return 0;
    }

    if (info.iFrameSizeInBytes > ctx->out_cap) {
        uint8_t* grown = (uint8_t*)realloc(ctx->out_buf, (size_t)info.iFrameSizeInBytes);
        if (!grown) return -3;
        ctx->out_buf = grown;
        ctx->out_cap = info.iFrameSizeInBytes;
    }

    int off = 0;
    for (int i = 0; i < info.iLayerNum; i++) {
        DiscSLayerBSInfo* layer = &info.sLayerInfo[i];
        int layer_bytes = 0;
        for (int j = 0; j < layer->iNalCount; j++) {
            layer_bytes += layer->pNalLengthInByte[j];
        }
        if (layer_bytes > 0 && off + layer_bytes <= ctx->out_cap) {
            memcpy(ctx->out_buf + off, layer->pBsBuf, (size_t)layer_bytes);
            off += layer_bytes;
        }
    }

    *out_data = ctx->out_buf;
    *out_len = off;
    *out_is_keyframe = (info.eFrameType == DISC_OH264_FRAME_IDR) ? 1 : 0;
    return 0;
}

static int oh264_set_bitrate(DiscOpenH264* ctx, int bitrate_kbps) {
    if (!ctx || !ctx->enc || bitrate_kbps <= 0) return -1;
    typedef struct { int iLayer; int iBitrate; } SBitrateInfo;
    SBitrateInfo max_bi = {0, bitrate_kbps * 1500};
    SBitrateInfo bi = {0, bitrate_kbps * 1000};
    int rc;
    if (bitrate_kbps > ctx->bitrate_kbps) {
        ctx->enc->lpVtbl->SetOption(ctx->enc, DISC_ENCODER_OPTION_MAX_BITRATE, &max_bi);
        rc = ctx->enc->lpVtbl->SetOption(ctx->enc, DISC_ENCODER_OPTION_BITRATE, &bi);
    } else {
        rc = ctx->enc->lpVtbl->SetOption(ctx->enc, DISC_ENCODER_OPTION_BITRATE, &bi);
        ctx->enc->lpVtbl->SetOption(ctx->enc, DISC_ENCODER_OPTION_MAX_BITRATE, &max_bi);
    }
    if (rc == 0) {
        ctx->bitrate_kbps = bitrate_kbps;
    }
    return rc;
}

static void oh264_destroy(DiscOpenH264* ctx) {
    if (!ctx) return;
    if (ctx->enc) {
        ctx->enc->lpVtbl->Uninitialize(ctx->enc);
        if (ctx->destroy_fn) ctx->destroy_fn(ctx->enc);
    }
    if (ctx->dll) FreeLibrary(ctx->dll);
    if (ctx->i420) free(ctx->i420);
    if (ctx->out_buf) free(ctx->out_buf);
    free(ctx);
}
